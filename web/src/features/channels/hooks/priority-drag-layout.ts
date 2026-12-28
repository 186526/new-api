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
import type {
  PriorityDrop,
  PriorityPosition,
} from '../lib/channel-priority-order'
import type { Channel } from '../types'

export function scrollParent(element: HTMLElement): HTMLElement {
  let parent = element.parentElement
  while (parent) {
    if (/(auto|scroll)/.test(getComputedStyle(parent).overflowY)) return parent
    parent = parent.parentElement
  }
  return document.documentElement
}

type DragSlot = {
  id: number
  element: HTMLElement
  rect: DOMRect
  transform: string
  minHeight: string
  willChange: string
  boxShadow: string
  backgroundColor: string
  x: number
  y: number
}

export type DragPoint = {
  pointerId: number
  id: number
  startX: number
  startY: number
  x: number
  y: number
  moved: boolean
  clone: HTMLElement | null
  overlay: HTMLElement | null
  feedback: HTMLElement | null
  insertion: HTMLElement | null
  insertionY: number | null
  drop: PriorityDrop | null
  source: HTMLElement
  opacity: string
  outline: string
  scroller: HTMLElement
  scrollBounds: DOMRect
  rootBounds: DOMRect
  target: string
  slots: DragSlot[]
  slotsByID: Map<number, DragSlot>
  items: Channel[]
  ordered: Channel[]
  hitIndex: number
  hitTarget: number | null
  horizontal: boolean
  table: boolean
  destination: DOMRect | null
  scrollTop: number
  scrollLeft: number
  lastFrame: number
  commit: boolean
}

function measureSlots(
  current: DragPoint,
  root: HTMLElement
): DOMRect | undefined {
  // Batch every layout read before adding the ghost or writing styles.
  const elements = [
    ...root.querySelectorAll<HTMLElement>('[data-sortable-id^="channel:"]'),
  ]
  current.slots = elements.map((element) => ({
    id: Number(element.dataset.sortableId?.split(':')[1]),
    element,
    rect: element.getBoundingClientRect(),
    transform: element.style.transform,
    minHeight: element.style.minHeight,
    willChange: element.style.willChange,
    boxShadow: element.style.boxShadow,
    backgroundColor: element.style.backgroundColor,
    x: 0,
    y: 0,
  }))
  current.slotsByID = new Map(current.slots.map((slot) => [slot.id, slot]))
  const origin = current.slotsByID.get(current.id)?.rect
  if (!origin) return
  current.table = current.source.tagName === 'TR'
  current.scrollBounds = current.scroller.getBoundingClientRect()
  current.rootBounds = root.getBoundingClientRect()
  current.scrollTop = current.scroller.scrollTop
  current.scrollLeft = current.scroller.scrollLeft
  current.horizontal =
    !current.table &&
    current.slots.some(
      (slot, index) =>
        index > 0 &&
        Math.abs(
          slot.rect.top - (current.slots[index - 1]?.rect.top ?? Infinity)
        ) < 4
    )
  current.destination = origin
  current.moved = true

  return origin
}

function dragPreview(current: DragPoint, origin: DOMRect): HTMLElement {
  let clone: HTMLElement
  if (current.table) {
    clone = document.createElement('div')
    const identity = document.createElement('div')
    identity.className = 'flex min-w-0 items-center gap-2 px-3 pt-3 text-sm'
    const name = document.createElement('span')
    name.className = 'min-w-0 flex-1 truncate font-medium'
    // Read displayed text so the preview respects the visibility toggle.
    name.textContent =
      current.source.querySelector('[data-column-id="name"]')?.textContent ?? ''
    const priority = document.createElement('span')
    priority.dataset.columnId = 'priority'
    priority.className = 'text-muted-foreground shrink-0 font-mono text-xs'
    const value = document.createElement('span')
    value.dataset.slot = 'numeric-spinner-value'
    value.textContent =
      current.source.querySelector(
        '[data-column-id="priority"] [data-slot="numeric-spinner-value"]'
      )?.textContent ?? ''
    priority.append(value)
    identity.append(name, priority)
    clone.append(identity)
  } else clone = current.source.cloneNode(true) as HTMLElement
  clone.style.animation = 'none'
  clone.removeAttribute('id')
  clone.removeAttribute('data-sortable-id')
  clone
    .querySelectorAll('[id]')
    .forEach((element) => element.removeAttribute('id'))
  const ghost = clone
  ghost.dataset.originX = String(origin.left)
  ghost.dataset.originY = String(origin.top)
  Object.assign(ghost.style, {
    position: 'absolute',
    left: current.table ? '0' : `${origin.left}px`,
    top: current.table ? '0' : `${origin.top}px`,
    margin: '0',
    width: current.table ? '300px' : `${origin.width}px`,
    maxWidth: 'calc(100vw - 16px)',
    height: current.table ? 'auto' : `${origin.height}px`,
    pointerEvents: 'none',
    background: 'var(--card)',
    borderRadius: 'var(--radius)',
    boxShadow: '0 12px 28px #0003',
    outline: '1px solid var(--primary)',
    overflow: 'hidden',
    willChange: 'transform',
  })

  return ghost
}

function mountFeedback(current: DragPoint, ghost: HTMLElement): HTMLElement {
  const overlay = document.createElement('div')
  Object.assign(overlay.style, {
    position: 'fixed',
    inset: '0',
    overflow: 'hidden',
    pointerEvents: 'none',
    zIndex: '1000',
  })
  overlay.setAttribute('aria-hidden', 'true')
  overlay.inert = true
  const insertion = document.createElement('div')
  insertion.dataset.priorityInsertion = ''
  insertion.hidden = true
  Object.assign(insertion.style, {
    position: 'absolute',
    left: '0',
    top: '0',
    background: 'var(--warning)',
    borderRadius: '999px',
    boxShadow: '0 0 0 2px var(--background)',
    pointerEvents: 'none',
  })
  const feedback = document.createElement('div')
  Object.assign(feedback.style, {
    position: current.table ? 'relative' : 'absolute',
    left: '0',
    top: '0',
    width: '300px',
    maxWidth: 'calc(100vw - 16px)',
    pointerEvents: 'none',
    willChange: 'transform',
  })
  if (current.table) {
    feedback.dataset.priorityView = 'table'
    ghost.append(feedback)
    overlay.append(insertion, ghost)
  } else overlay.append(ghost, insertion, feedback)
  document.body.append(overlay)
  current.feedback = feedback
  current.insertion = insertion
  current.overlay = overlay
  current.clone = ghost

  return feedback
}

export function beginPriorityDrag(
  current: DragPoint,
  root: HTMLElement,
  begin: () => void
): HTMLElement | undefined {
  const origin = measureSlots(current, root)
  if (!origin) return
  begin()
  const feedback = mountFeedback(current, dragPreview(current, origin))
  for (const slot of current.slots) {
    slot.element.style.willChange = 'transform'
    if (slot.element.tagName !== 'TR') {
      slot.element.style.minHeight = `${slot.rect.height}px`
    }
  }
  current.source.style.opacity = '0.2'
  current.source.style.outline = '2px dashed var(--primary)'
  root.dataset.priorityDragging = 'true'

  return feedback
}

function nearestSlot(
  current: DragPoint,
  pointerX: number,
  pointerY: number
): number {
  let hitIndex = -1
  let distance = Infinity
  for (const [index, slot] of current.slots.entries()) {
    const dx = pointerX - slot.rect.left - slot.rect.width / 2
    const dy = pointerY - slot.rect.top - slot.rect.height / 2
    const squared = dx * dx + dy * dy
    if (squared < distance) {
      hitIndex = index
      distance = squared
    }
  }

  return hitIndex
}

export function findPriorityDrop(
  current: DragPoint,
  scrollX: number,
  scrollY: number,
  desc: boolean
): PriorityDrop | null {
  const pointerX = current.x + scrollX
  const pointerY = current.y + scrollY
  const hitIndex = nearestSlot(current, pointerX, pointerY)
  let next: PriorityDrop | null = null
  const slot = current.slots[hitIndex]
  if (
    slot &&
    pointerX >= slot.rect.left - 8 &&
    pointerX <= slot.rect.right + 8 &&
    pointerY >= slot.rect.top - 8 &&
    pointerY <= slot.rect.bottom + 8 &&
    current.x >= current.rootBounds.left &&
    current.x <= current.rootBounds.right &&
    current.y >= current.rootBounds.top &&
    current.y <= current.rootBounds.bottom
  ) {
    if (current.table) {
      current.hitIndex = hitIndex
      current.hitTarget = slot.id === current.id ? null : slot.id
    } else if (hitIndex !== current.hitIndex) {
      current.hitIndex = hitIndex
      const occupant = current.ordered[hitIndex]
      // Resolve the card/row now occupying this slot, not its original ID.
      // A moving placeholder retains the previous target instead of resetting.
      if (occupant && occupant.id !== current.id) {
        current.hitTarget = occupant.id
      }
    }
    if (current.hitTarget !== null) {
      const offset = current.horizontal
        ? pointerX - slot.rect.left
        : pointerY - slot.rect.top
      const size = current.horizontal ? slot.rect.width : slot.rect.height
      const edge = Math.min(current.table ? 10 : 24, size * 0.18)
      const leading: PriorityPosition = desc ? 'before' : 'after'
      const trailing: PriorityPosition = desc ? 'after' : 'before'
      let leadingEdge = edge
      let trailingEdge = size - edge
      if (current.drop?.target_id === current.hitTarget) {
        leadingEdge += current.drop.position === leading ? 3 : -3
        trailingEdge += current.drop.position === trailing ? -3 : 3
      }
      let position: PriorityPosition = 'same'
      if (offset < leadingEdge) position = leading
      else if (offset > trailingEdge) position = trailing
      next = { id: current.id, target_id: current.hitTarget, position }
    }
  } else {
    current.hitIndex = -1
    current.hitTarget = null
  }

  return next
}

export function moveDragFeedback(
  current: DragPoint,
  scrollX: number,
  scrollY: number
): void {
  if (current.feedback) {
    const left = Math.max(8, Math.min(current.x + 16, window.innerWidth - 308))
    const top = Math.max(
      8,
      Math.min(
        current.table ? current.y - 132 : current.y + 20,
        window.innerHeight - 148
      )
    )
    const floating = current.table ? current.clone : current.feedback
    if (floating) {
      floating.style.transform = `translate3d(${left}px, ${top}px, 0)`
    }
  }
  const destination = current.destination
  if (current.insertion) {
    current.insertion.hidden =
      !current.drop || current.drop.position === 'same' || !destination
    if (!current.insertion.hidden && destination) {
      const left = destination.left - scrollX
      const top = (current.insertionY ?? destination.top) - scrollY
      const vertical = current.horizontal
      Object.assign(current.insertion.style, {
        transform: `translate3d(${vertical ? left - 6 : Math.max(left, current.scrollBounds.left)}px, ${vertical ? top : top - 2}px, 0)`,
        width: vertical
          ? '4px'
          : `${Math.min(destination.right - scrollX, current.scrollBounds.right) - Math.max(left, current.scrollBounds.left)}px`,
        height: vertical ? `${destination.height}px` : '4px',
      })
    }
  }
}
