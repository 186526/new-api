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
/** Reading one answer of a decision response, and its level keys. */
import { isJsonObject, textOrNull } from './json'

/**
 * One answer of a decision response. Every shape carries a confidence except
 * `noul`, which is the probability itself and may report none.
 */
export type SystemOneAnswer =
  | { type: 'noul'; value: number; confidence: number | null }
  | {
      type: 'choice'
      choice: string
      confidence: number | null
      probabilities: { name: string; value: number }[]
    }
  | {
      type: 'score'
      score: number
      confidence: number | null
      legend: { level: string; label: string }[]
      probabilities: { name: string; value: number }[]
    }
  | {
      type: 'box'
      box: { top: number; bottom: number; left: number; right: number }
      confidence: number | null
    }

/** A finite number the response reported, or null when it reported none. */
function reportedNumber(value: unknown): number | null {
  if (typeof value !== 'number' || !Number.isFinite(value)) return null
  return value
}

/**
 * A reported fraction: a probability or a confidence, which the contract
 * defines on 0..1. A value written outside that range is held to it, so the
 * card neither prints a negative share nor a complement above 100 percent.
 * A score is a level index rather than a fraction, and a box edge is already
 * held to the image by `box-overlay`, so neither is read through this.
 */
function reportedFraction(value: unknown): number | null {
  const number = reportedNumber(value)
  if (number === null) return null
  return Math.min(1, Math.max(0, number))
}

type ProbabilityEntry = { name: string; value: number }

function probabilityEntries(probabilities: unknown): ProbabilityEntry[] {
  if (!isJsonObject(probabilities)) return []
  const entries: ProbabilityEntry[] = []
  for (const [name, raw] of Object.entries(probabilities)) {
    const value = reportedFraction(raw)
    if (value !== null) entries.push({ name, value })
  }
  return entries
}

/**
 * The level number a probability or legend key names, or null when the key is
 * not written as an integer. `Number('')` and `Number(' ')` are 0, so reading
 * a key through `Number` alone would let an empty key stand in for level 0 and
 * push the real `"0"` entry out of its place. A key longer than the safe
 * integer range reads as `Infinity` or collides with its neighbour once
 * converted, so it names no level either.
 */
export function levelFromName(name: string): number | null {
  const trimmed = name.trim()
  if (!/^-?\d+$/.test(trimmed)) return null
  const level = Number(trimmed)
  return Number.isSafeInteger(level) ? level : null
}

/** The sort weight of a level key: its number, or after every numbered key. */
function levelOrder(name: string): number {
  return levelFromName(name) ?? Number.MAX_SAFE_INTEGER
}

/** A legend value as the text a card can show: strings stay as written. */
function legendLabel(value: unknown): string | null {
  if (typeof value === 'string') return value
  if (value === undefined || value === null) return null
  if (isLosslessLabel(value)) {
    const what = textOrNull(value.what) ?? ''
    return value.examples && value.examples.length > 0
      ? `${what}: ${value.examples.join(', ')}`
      : what
  }
  return JSON.stringify(value)
}

type LosslessLabel = { what: string; examples?: string[] }

/** Whether a legend object is exactly `{what, examples}` and loses nothing. */
function isLosslessLabel(value: unknown): value is LosslessLabel {
  if (!isJsonObject(value)) return false
  const keys = Object.keys(value)
  if (keys.some((key) => key !== 'what' && key !== 'examples')) return false
  if (typeof value.what !== 'string') return false
  if (value.examples === undefined) return true
  return (
    Array.isArray(value.examples) &&
    value.examples.every((example) => typeof example === 'string')
  )
}

export function parseAnswer(raw: unknown): SystemOneAnswer | null {
  if (!isJsonObject(raw)) return null
  const confidence = reportedFraction(raw.confidence)

  switch (raw.type) {
    case 'noul': {
      const value = reportedFraction(raw.noul ?? raw.probability ?? raw.value)
      if (value === null) return null
      return { type: 'noul', value, confidence }
    }
    case 'choice': {
      if (typeof raw.choice !== 'string') return null
      const probabilities = probabilityEntries(raw.probabilities).sort(
        (left, right) => right.value - left.value
      )
      return {
        type: 'choice',
        choice: raw.choice,
        confidence,
        probabilities,
      }
    }
    case 'score': {
      const score = reportedNumber(raw.score)
      if (score === null) return null
      const legend: { level: string; label: string }[] = []
      if (isJsonObject(raw.legend)) {
        for (const [level, value] of Object.entries(raw.legend)) {
          const label = legendLabel(value)
          if (label !== null) legend.push({ level, label })
        }
      }
      const probabilities = probabilityEntries(raw.probabilities).sort(
        (left, right) => levelOrder(left.name) - levelOrder(right.name)
      )
      return {
        type: 'score',
        score,
        confidence,
        legend,
        probabilities,
      }
    }
    case 'box': {
      const box = isJsonObject(raw.box) ? raw.box : raw
      const top = reportedNumber(box.top)
      const bottom = reportedNumber(box.bottom)
      const left = reportedNumber(box.left)
      const right = reportedNumber(box.right)
      if (top === null || bottom === null || left === null || right === null) {
        return null
      }
      return { type: 'box', box: { top, bottom, left, right }, confidence }
    }
    default:
      return null
  }
}
