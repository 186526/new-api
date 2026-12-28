/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import {
  animate,
  type AnimationPlaybackControls,
  type ValueAnimationTransition,
} from 'motion'
import { useReducedMotion } from 'motion/react'
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type PointerEvent,
} from 'react'

import {
  previewPriorityDrop,
  type PriorityDrop,
} from '../lib/channel-priority-order'
import type { Channel } from '../types'
import {
  type DragPoint,
  beginPriorityDrag,
  findPriorityDrop,
  moveDragFeedback,
  scrollParent,
} from './priority-drag-layout'
import type { useChannelPriorityOrder } from './use-channel-priority-order'

function animateDragTransform(
  element: HTMLElement,
  transform: string,
  transition: ValueAnimationTransition<string>
): AnimationPlaybackControls {
  // Animate the value directly so Motion cannot reapply a DOM transform after
  // cleanup and React's final reorder have restored the row's natural position.
  return animate(
    element.style.transform || 'translate3d(0px, 0px, 0px)',
    transform,
    {
      ...transition,
      onUpdate: (value) => {
        element.style.transform = value
      },
    }
  )
}

type DragOptions = {
  items: Channel[]
  desc: boolean
  enabled: boolean
  scope: string
  begin: () => void
  select: (drop: PriorityDrop | null) => void
  commit: () => Promise<void>
  cancel: () => void
  previewStore: ReturnType<typeof useChannelPriorityOrder>['previewStore']
}

/** The gesture keeps React rows and DOM order fixed. Only transforms change. */
export function useChannelPriorityDrag(options: DragOptions) {
  const root = useRef<HTMLDivElement>(null)
  const point = useRef<DragPoint | null>(null)
  const [feedbackContainer, setFeedbackContainer] =
    useState<HTMLElement | null>(null)
  const frame = useRef<number | undefined>(undefined)
  const released = useRef<DragPoint | null>(null)
  const landing = useRef<AnimationPlaybackControls | null>(null)
  const animations = useRef(new Map<HTMLElement, AnimationPlaybackControls>())
  const latest = useRef(options)
  latest.current = options
  const reduced = useReducedMotion()
  const transition = useMemo(
    () =>
      reduced
        ? { duration: 0 }
        : { type: 'spring' as const, stiffness: 450, damping: 38 },
    [reduced]
  )

  const clearVisuals = useCallback((current: DragPoint) => {
    current.overlay?.remove()
    setFeedbackContainer(null)
    current.source.style.opacity = current.opacity
    current.source.style.outline = current.outline
    for (const slot of current.slots) {
      animations.current.get(slot.element)?.stop()
      Object.assign(slot.element.style, {
        transform: slot.transform,
        minHeight: slot.minHeight,
        willChange: slot.willChange,
        boxShadow: slot.boxShadow,
        backgroundColor: slot.backgroundColor,
      })
      delete slot.element.dataset.priorityDrop
    }
    animations.current.clear()
    if (root.current) delete root.current.dataset.priorityDragging
    released.current = null
  }, [])

  const preview = useCallback(
    (current: DragPoint, drop: PriorityDrop | null, settling = false) => {
      const ordered = drop
        ? previewPriorityDrop(current.items, drop, latest.current.desc)
        : current.items
      current.ordered = ordered
      current.drop = drop
      if (current.clone) {
        current.clone.style.outline =
          drop && drop.position !== 'same'
            ? '1px solid var(--warning)'
            : '1px solid var(--primary)'
      }
      const targetPriority =
        current.items.find((item) => item.id === drop?.target_id)?.priority ?? 0
      current.insertionY = null
      if (current.table && drop && drop.position !== 'same') {
        const tierIDs = new Set(
          current.items
            .filter(
              (item) =>
                item.id !== current.id &&
                (item.priority ?? 0) === targetPriority
            )
            .map((item) => item.id)
        )
        const tier = current.slots.filter((slot) => tierIDs.has(slot.id))
        const before = (drop.position === 'before') === latest.current.desc
        current.insertionY =
          (before ? tier[0]?.rect.top : tier.at(-1)?.rect.bottom) ?? null
      }
      for (const [index, item] of ordered.entries()) {
        const slot = current.slotsByID.get(item.id)
        const destination = current.slots[index]?.rect
        if (!slot || !destination) continue
        const joining =
          drop?.position === 'same' &&
          item.id !== current.id &&
          (item.priority ?? 0) === targetPriority
        if (joining) slot.element.dataset.priorityDrop = 'same'
        else delete slot.element.dataset.priorityDrop
        slot.element.style.boxShadow = joining
          ? 'inset 0 0 0 2px var(--primary)'
          : slot.boxShadow
        if (current.table) {
          slot.element.style.backgroundColor = joining
            ? 'color-mix(in srgb, var(--primary) 8%, var(--card))'
            : slot.backgroundColor
        }
        const x = destination.left - slot.rect.left
        const y = destination.top - slot.rect.top
        if (item.id === current.id) current.destination = destination
        // Table rows remain stable hit targets; animate the result on release.
        if (current.table && !settling) continue
        if (slot.x === x && slot.y === y) continue
        slot.x = x
        slot.y = y
        const transform = `translate3d(${x}px, ${y}px, 0)`
        animations.current.get(slot.element)?.stop()
        if (item.id === current.id) {
          if (!current.table) slot.element.style.transform = transform
        } else if (transition.duration === 0) {
          slot.element.style.transform = transform
        } else {
          animations.current.set(
            slot.element,
            animateDragTransform(slot.element, transform, transition)
          )
        }
      }
    },
    [transition]
  )

  const stop = useCallback(
    (commit = false) => {
      const current = point.current
      if (!current) {
        if (released.current && !commit) {
          released.current.commit = false
          landing.current?.complete()
        }
        return
      }
      point.current = null
      if (frame.current !== undefined) cancelAnimationFrame(frame.current)
      frame.current = undefined
      if (root.current?.hasPointerCapture(current.pointerId)) {
        root.current.releasePointerCapture(current.pointerId)
      }
      if (!current.moved || !current.clone) return
      if (current.feedback) current.feedback.hidden = true
      if (current.insertion) current.insertion.hidden = true
      current.commit = commit && !!current.target
      released.current = current
      if (transition.duration === 0) {
        clearVisuals(current)
        if (current.commit) void latest.current.commit()
        else latest.current.cancel()
        return
      }
      if (current.table) {
        if (current.overlay) current.overlay.hidden = true
        if (!current.commit) {
          clearVisuals(current)
          latest.current.cancel()
          return
        }
        current.source.style.opacity = current.opacity
        preview(current, current.drop, true)
        const source = current.slotsByID.get(current.id)
        if (!source) {
          clearVisuals(current)
          latest.current.cancel()
          return
        }
        landing.current = animateDragTransform(
          current.source,
          `translate3d(${source.x}px, ${source.y}px, 0)`,
          {
            ...transition,
            onComplete: () => {
              clearVisuals(current)
              if (current.commit) void latest.current.commit()
              else latest.current.cancel()
            },
          }
        )
        return
      }
      if (!current.commit) preview(current, null)
      const origin = current.slotsByID.get(current.id)?.rect
      const target = current.destination ?? origin
      if (!origin || !target) {
        clearVisuals(current)
        latest.current.cancel()
        return
      }
      const x =
        target.left -
        origin.left -
        current.scroller.scrollLeft +
        current.scrollLeft
      const y =
        target.top - origin.top - current.scroller.scrollTop + current.scrollTop
      landing.current = animateDragTransform(
        current.clone,
        `translate3d(${x}px, ${y}px, 0)`,
        {
          ...transition,
          onComplete: () => {
            clearVisuals(current)
            // Commit changes React's order exactly once, after the visual landing.
            if (current.commit) void latest.current.commit()
            else latest.current.cancel()
          },
        }
      )
    },
    [clearVisuals, preview, transition]
  )

  const tick = useCallback(
    (time: number) => {
      frame.current = undefined
      const current = point.current
      if (!current || !root.current) return
      if (!current.moved) {
        if (
          Math.hypot(current.x - current.startX, current.y - current.startY) <=
          4
        ) {
          return
        }

        const feedback = beginPriorityDrag(
          current,
          root.current,
          latest.current.begin
        )
        if (!feedback) return
        setFeedbackContainer(feedback)
      }
      // No geometry reads, sorting or React table updates in the pointer frame.
      const scrollBefore = current.scroller.scrollTop
      const bounds = current.scrollBounds
      const elapsed = current.lastFrame
        ? Math.min(32, time - current.lastFrame)
        : 16
      current.lastFrame = time
      if (current.x >= bounds.left && current.x <= bounds.right) {
        if (current.y < bounds.top + 32) {
          current.scroller.scrollTop -= elapsed * 0.45
        } else if (current.y > bounds.bottom - 32) {
          current.scroller.scrollTop += elapsed * 0.45
        }
      }
      const scrollX = current.scroller.scrollLeft - current.scrollLeft
      const scrollY = current.scroller.scrollTop - current.scrollTop
      const next = findPriorityDrop(
        current,
        scrollX,
        scrollY,
        latest.current.desc
      )
      if (current.clone && !current.table) {
        current.clone.style.transform = `translate3d(${current.x - current.startX}px, ${current.y - current.startY}px, 0)`
      }
      const key = next ? `${next.target_id}:${next.position}` : ''
      if (key !== current.target) {
        current.target = key
        preview(current, next)
        latest.current.select(next)
      }
      moveDragFeedback(current, scrollX, scrollY)
      // Idle pointers do not run a perpetual frame loop. Continue only to scroll.
      if (current.scroller.scrollTop !== scrollBefore) {
        frame.current = requestAnimationFrame(tick)
      }
    },
    [preview]
  )

  const start = useCallback(
    (event: PointerEvent<HTMLButtonElement>, id: number) => {
      if (
        !latest.current.enabled ||
        point.current ||
        released.current ||
        event.button !== 0
      ) {
        return
      }
      const source = root.current?.querySelector<HTMLElement>(
        `[data-sortable-id="channel:${id}"]`
      )
      if (!source || !root.current) return
      event.preventDefault()
      event.currentTarget.focus({ preventScroll: true })
      point.current = {
        pointerId: event.pointerId,
        id,
        startX: event.clientX,
        startY: event.clientY,
        x: event.clientX,
        y: event.clientY,
        moved: false,
        clone: null,
        overlay: null,
        feedback: null,
        insertion: null,
        insertionY: null,
        drop: null,
        source,
        opacity: source.style.opacity,
        outline: source.style.outline,
        scroller: scrollParent(source),
        scrollBounds: new DOMRect(),
        rootBounds: new DOMRect(),
        target: '',
        slots: [],
        slotsByID: new Map(),
        items: latest.current.items,
        ordered: latest.current.items,
        hitIndex: -1,
        hitTarget: null,
        horizontal: false,
        table: false,
        destination: null,
        scrollTop: 0,
        scrollLeft: 0,
        lastFrame: 0,
        commit: false,
      }
      root.current.setPointerCapture(event.pointerId)
    },
    []
  )

  const keyDown = useCallback(
    (event: KeyboardEvent<HTMLButtonElement>, id: number) => {
      if (event.key === 'Escape') {
        stop()
        latest.current.cancel()
        return
      }
      if (!latest.current.enabled || point.current || released.current) return
      const index = latest.current.items.findIndex((item) => item.id === id)
      let delta = 0
      if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') delta = -1
      if (event.key === 'ArrowRight' || event.key === 'ArrowDown') delta = 1
      if (!delta) return
      event.preventDefault()
      const target = latest.current.items[index + delta]
      if (!target) return
      latest.current.begin()
      latest.current.select({
        id,
        target_id: target.id,
        position: delta < 0 === latest.current.desc ? 'before' : 'after',
      })
      void latest.current.commit()
    },
    [stop]
  )

  useEffect(
    () =>
      options.previewStore.subscribe(() => {
        const current = point.current ?? released.current
        if (!current?.clone) return
        const { drop, preview } = options.previewStore.getSnapshot()
        let priority =
          current.items.find((item) => item.id === current.id)?.priority ?? 0
        if (drop?.id === current.id) {
          if (drop.position === 'same') {
            priority =
              current.items.find((item) => item.id === drop.target_id)
                ?.priority ?? 0
          }
          if (preview) {
            priority =
              preview.items.find((item) => item.id === current.id)?.priority ??
              priority
          }
        }
        const value = current.clone.querySelector<HTMLElement>(
          '[data-column-id="priority"] [data-slot="numeric-spinner-value"]'
        )
        if (value instanceof HTMLInputElement) value.value = String(priority)
        else if (value) {
          value.textContent = String(priority)
          value.title = String(priority)
        }
      }),
    [options.previewStore]
  )

  useEffect(() => {
    stop()
  }, [options.scope, options.enabled, stop])
  useEffect(() => {
    const cancel = () => stop()
    const key = (event: globalThis.KeyboardEvent) => {
      if (event.key === 'Escape') cancel()
    }
    window.addEventListener('blur', cancel)
    window.addEventListener('resize', cancel)
    window.addEventListener('keydown', key)
    return () => {
      window.removeEventListener('blur', cancel)
      window.removeEventListener('resize', cancel)
      window.removeEventListener('keydown', key)
      if (frame.current !== undefined) cancelAnimationFrame(frame.current)
      if (released.current) released.current.commit = false
      landing.current?.stop()
      if (point.current) clearVisuals(point.current)
      if (released.current) clearVisuals(released.current)
      point.current = null
    }
  }, [clearVisuals, stop])

  return {
    root,
    feedbackContainer,
    start,
    keyDown,
    rootEvents: {
      onPointerMove: (event: PointerEvent<HTMLDivElement>) => {
        if (point.current?.pointerId !== event.pointerId) return
        point.current.x = event.clientX
        point.current.y = event.clientY
        if (frame.current === undefined) {
          frame.current = requestAnimationFrame(tick)
        }
      },
      onPointerUp: (event: PointerEvent<HTMLDivElement>) => {
        if (point.current?.pointerId !== event.pointerId) return
        point.current.x = event.clientX
        point.current.y = event.clientY
        if (frame.current !== undefined) cancelAnimationFrame(frame.current)
        tick(performance.now())
        stop(true)
      },
      onPointerCancel: () => {
        if (point.current) stop()
      },
      onLostPointerCapture: () => {
        if (point.current) stop()
      },
    },
  }
}
