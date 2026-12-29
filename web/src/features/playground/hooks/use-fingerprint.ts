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
import { useEffect, useRef, useState } from 'react'

import {
  previewFingerprint,
  runFingerprint,
  type Estimate,
  type FingerprintOptions,
  type FingerprintTarget,
} from '../lib/dubias'
import type {
  FingerprintEnd,
  FingerprintEvent,
  FingerprintResult,
  FingerprintSample,
  ProbeProgress,
} from '../lib/dubias-events'

export type ProgressState = {
  samples: FingerprintSample[]
  ranking?: FingerprintResult
  probe?: ProbeProgress
  end?: FingerprintEnd
}
type Preview = {
  options: FingerprintOptions
  quote?: Estimate
  error?: unknown
}
type Phase = 'preview' | 'running' | 'stopped' | 'finished'
type Round = { phase: Phase; error?: unknown }
const defaults: FingerprintOptions = {
  protocol: 'chat',
  image: false,
  tokenizer: false,
  parallel: true,
}

function updateProgress(
  current: ProgressState,
  event: FingerprintEvent
): ProgressState {
  switch (event.event) {
    case 'started':
      return current
    case 'sample': {
      const samples = current.samples.filter(
        (row) => row.index !== event.sample.index
      )
      samples.push(event.sample)
      return {
        ...current,
        samples: samples.sort((left, right) => left.index - right.index),
      }
    }
    case 'ranking':
      return { ...current, ranking: event.ranking }
    case 'tokenizer':
      return { ...current, probe: event }
    case 'done':
    case 'error':
      return { ...current, samples: event.samples, end: event }
  }
}

function timeout(
  controller: AbortController,
  delay: number
): ReturnType<typeof setTimeout> {
  return setTimeout(
    () => controller.abort(new DOMException('Timeout', 'TimeoutError')),
    delay
  )
}

function usePreview(
  target: FingerprintTarget,
  options: FingerprintOptions,
  active: boolean
) {
  const { model, group, userId } = target
  const [preview, setPreview] = useState<Preview>()
  useEffect(() => {
    if (!active) return
    const controller = new AbortController()
    let expiry: ReturnType<typeof setTimeout> | undefined
    let disposed = false
    const timer = setTimeout(async () => {
      const deadline = timeout(controller, 45000)
      try {
        const quote = await previewFingerprint(
          { target: { model, group, userId }, controller },
          options
        )
        if (disposed) return
        setPreview({ options, quote })
        expiry = setTimeout(
          () =>
            setPreview({
              options,
              error: new DOMException('Timeout', 'TimeoutError'),
            }),
          quote.expires_at * 1000 - Date.now()
        )
      } catch (error) {
        if (!disposed) {
          setPreview({ options, error: controller.signal.reason ?? error })
        }
      } finally {
        clearTimeout(deadline)
      }
    }, 240)
    return () => {
      disposed = true
      clearTimeout(timer)
      clearTimeout(expiry)
      controller.abort()
    }
  }, [active, model, group, userId, options])
  return preview?.options === options ? preview : undefined
}

export function useFingerprint(target: FingerprintTarget, open: boolean) {
  const [options, setOptions] = useState(defaults)
  const [round, setRound] = useState<Round>({ phase: 'preview' })
  const [progress, setProgress] = useState<ProgressState>({ samples: [] })
  const pending = useRef<AbortController | null>(null)
  const budget = options.budget
  const invalid =
    budget !== undefined &&
    (!Number.isInteger(budget) || budget < -1 || budget > 24576)
  const preview = usePreview(
    target,
    options,
    open && !invalid && round.phase === 'preview'
  )
  useEffect(() => () => pending.current?.abort(), [])

  function reset() {
    pending.current?.abort()
    pending.current = null
    setRound({ phase: 'preview' })
    setProgress({ samples: [] })
    setOptions({ ...options })
  }
  function stop() {
    pending.current?.abort()
    pending.current = null
    setRound({ phase: 'stopped' })
  }
  async function start() {
    const quote = preview?.quote
    if (!quote || pending.current || round.phase !== 'preview') return
    if (quote.expires_at * 1000 <= Date.now()) {
      reset()
      return
    }
    const controller = new AbortController()
    pending.current = controller
    setRound({ phase: 'running' })
    const deadline = timeout(controller, 630000)
    try {
      await runFingerprint({
        target,
        estimate: quote,
        controller,
        notify: (event) => {
          if (!controller.signal.aborted) {
            setProgress((current) => updateProgress(current, event))
          }
        },
      })
      if (pending.current === controller) setRound({ phase: 'finished' })
    } catch (error) {
      if (pending.current === controller) {
        setRound({
          phase: 'finished',
          error: controller.signal.reason ?? error,
        })
      }
    } finally {
      clearTimeout(deadline)
      if (pending.current === controller) pending.current = null
    }
  }
  return {
    options,
    setOptions,
    invalid,
    quote: preview?.quote,
    error: round.error ?? preview?.error,
    phase: round.phase,
    progress,
    reset,
    stop,
    start,
  }
}
