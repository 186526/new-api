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
/**
 * Resolving the image a box question asks about: the state path its
 * instruction names, read through the assets the request carried.
 */
import { isJsonObject, textOrNull, type SystemOneJsonObject } from './json'

/**
 * The image part each box question asks about, keyed by question name.
 *
 * A box question names the image to search with a backticked token, a path into
 * `state` (`photo`, `frames[2].frame`, `faces.happy`); the string the path
 * reaches names an asset, as the whole value or inside a longer string. An
 * asset name written in the instruction without a token is the picture to
 * compare against, not the canvas, so it is never chosen here: a request that
 * sent several images and names no path draws nothing rather than guessing.
 *
 * A token that reaches an inline `data_base64` asset names no local picture, so
 * the question draws nothing either; when several tokens name different images,
 * the question names no single canvas. When the request attached exactly one
 * image and the question names no path, that image is the canvas.
 */
export function resolveQuestionImageParts(
  document: SystemOneJsonObject
): Map<string, string> {
  const resolved = new Map<string, string>()
  if (!isJsonObject(document.questions)) return resolved

  const assets = isJsonObject(document.assets) ? document.assets : {}
  const assetNames = Object.keys(assets)
  const assetParts = new Map<string, string>()
  for (const name of assetNames) {
    const raw = assets[name]
    if (!isJsonObject(raw)) continue
    const part = textOrNull(raw.part)
    if (part) assetParts.set(name, part)
  }
  const state = document.state
  const onlyPart = submittedImagePart(document)

  for (const [name, raw] of Object.entries(document.questions)) {
    if (!isJsonObject(raw) || raw.type !== 'box') continue
    const tokens = instructionStrings(raw.instructions).flatMap(
      backtickedTokens
    )
    const namedByToken = new Set<string>()
    let namesInlineImage = false
    let namesSeveralImages = false
    for (const token of tokens) {
      const value = stateValueAt(state, token)
      if (typeof value !== 'string') continue
      const referenced = assetsInString(value, assetNames)
      if (referenced.length > 1) {
        namesSeveralImages = true
        continue
      }
      if (referenced.length === 0) continue
      const [asset] = referenced
      if (assetParts.has(asset)) namedByToken.add(asset)
      else namesInlineImage = true
    }

    if (namedByToken.size === 1 && !namesInlineImage && !namesSeveralImages) {
      resolved.set(name, assetParts.get([...namedByToken][0]) as string)
      continue
    }
    if (namedByToken.size === 0 && !namesInlineImage && onlyPart) {
      resolved.set(name, onlyPart)
    }
  }
  return resolved
}

/**
 * The image part a request carried when it carried exactly one image. A
 * request that sent several images, or an inline image beside a local one,
 * names no single picture a box answer could be drawn on.
 */
export function submittedImagePart(
  document: SystemOneJsonObject
): string | undefined {
  if (!isJsonObject(document.assets)) return undefined
  const assets = Object.values(document.assets)
  if (assets.length !== 1) return undefined
  const [asset] = assets
  if (!isJsonObject(asset)) return undefined
  return textOrNull(asset.part) ?? undefined
}

/** Every string an instruction is written with, at any depth. */
function instructionStrings(value: unknown): string[] {
  if (typeof value === 'string') return [value]
  if (Array.isArray(value)) return value.flatMap(instructionStrings)
  if (isJsonObject(value)) {
    return Object.values(value).flatMap(instructionStrings)
  }
  return []
}

/** The segments of a state path: `frames[2].frame` reads as three steps. */
function pathSegments(path: string): (string | number)[] {
  const segments: (string | number)[] = []
  for (const match of path.matchAll(/\[\s*(\d+)\s*\]|([^.[\]]+)/g)) {
    if (match[1] !== undefined) {
      segments.push(Number(match[1]))
      continue
    }
    const name = match[2].trim()
    if (!name) return []
    segments.push(name)
  }
  return segments
}

/** The value a state path reaches, or undefined when the path does not. */
function stateValueAt(state: unknown, path: string): unknown {
  const segments = pathSegments(path)
  if (segments.length === 0) return undefined
  let current = state
  for (const segment of segments) {
    if (typeof segment === 'number') {
      if (!Array.isArray(current) || segment >= current.length) return undefined
      current = current[segment]
      continue
    }
    if (!isJsonObject(current)) return undefined
    current = current[segment]
  }
  return current
}

// A character that can continue an identifier: any letter or digit in any
// script, plus the two separators an asset name may carry. A surrogate pair is
// read whole, so an astral letter still counts as a letter.
const NAME_CHARACTER = /^[\p{L}\p{N}_-]$/u

/** The code point ending just before `at`, or undefined at the string start. */
function codePointBefore(value: string, at: number): string | undefined {
  if (at <= 0) return undefined
  const low = value.charCodeAt(at - 1)
  if (low >= 0xdc00 && low <= 0xdfff && at >= 2) {
    const high = value.charCodeAt(at - 2)
    if (high >= 0xd800 && high <= 0xdbff) return value.slice(at - 2, at)
  }
  return value.charAt(at - 1)
}

/** The code point starting at `at`, or undefined at the string end. */
function codePointAt(value: string, at: number): string | undefined {
  const code = value.codePointAt(at)
  return code === undefined ? undefined : String.fromCodePoint(code)
}

/**
 * Whether `name` sits in `value` at `at` as a whole name rather than as a
 * fragment of a longer one. `room` is named in `the room, not the bedroom`,
 * but not in `bedroom`: the character before it is a letter and the character
 * after it continues the word. The ends of the string count as boundaries, so
 * a name at the very start or end of the value still matches.
 *
 * A letter is any letter, not just a Latin one: `猫` does not sit inside
 * `熊猫`, and `é` does not sit inside `café`.
 *
 * Each side is read as one adjacent code point rather than as a slice of the
 * value: `assetsInString` calls this once per occurrence, and the state a
 * question points at has no length cap, so this check must stay O(1).
 */
function nameAt(value: string, at: number, name: string): boolean {
  const before = codePointBefore(value, at)
  if (before !== undefined && NAME_CHARACTER.test(before)) return false
  const after = codePointAt(value, at + name.length)
  return after === undefined || !NAME_CHARACTER.test(after)
}

/** The assets a string references: the whole value, or names written in it. */
function assetsInString(value: string, names: string[]): string[] {
  const trimmed = value.trim()
  if (names.includes(trimmed)) return [trimmed]
  const hits: { at: number; name: string }[] = []
  for (const name of names) {
    if (!name) continue
    let at = value.indexOf(name)
    while (at !== -1) {
      if (nameAt(value, at, name)) hits.push({ at, name })
      // Step one character, not one name: a name can begin inside the span an
      // earlier rejected attempt covered, as `a.a` does in `xa.a.a`.
      at = value.indexOf(name, at + 1)
    }
  }
  hits.sort(
    (left, right) => left.at - right.at || right.name.length - left.name.length
  )
  const referenced: string[] = []
  let end = 0
  for (const hit of hits) {
    if (hit.at < end) continue
    if (!referenced.includes(hit.name)) referenced.push(hit.name)
    end = hit.at + hit.name.length
  }
  return referenced
}

/** The names written between backticks in an instruction, in order. */
function backtickedTokens(instructions: string): string[] {
  return [...instructions.matchAll(/`([^`]+)`/g)].map((match) => match[1])
}
