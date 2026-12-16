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
/** Reading a request document back into the visual model. */
import { isJsonObject, textOrNull, type SystemOneJsonObject } from './json'
import type {
  SystemOneChoiceOption,
  SystemOneQuestion,
  SystemOneVisualAsset,
  VisualConversion,
} from './model'
import { stateFromDocument } from './state'

const QUESTION_KEYS = new Set(['type', 'instructions', 'criteria'])
const ASSET_KEYS = new Set(['type', 'part', 'format', 'data_base64'])
const DOCUMENT_KEYS = new Set(['model', 'state', 'questions', 'assets'])

/**
 * Projects a request document onto the visual model. A document that the
 * visual editor cannot reproduce exactly is refused rather than edited down,
 * so switching modes never discards a field the user wrote by hand.
 */
export function documentToVisual(
  value: SystemOneJsonObject,
  files: ReadonlyMap<string, File>
): VisualConversion {
  for (const key of Object.keys(value)) {
    if (!DOCUMENT_KEYS.has(key)) {
      return { ok: false, reason: 'unrepresentable', field: key }
    }
  }
  if (typeof value.model !== 'string') {
    return { ok: false, reason: 'unrepresentable', field: 'model' }
  }
  const state = stateFromDocument(value.state)
  if (!state) {
    return { ok: false, reason: 'unrepresentable', field: 'state' }
  }
  if (
    !isJsonObject(value.questions) ||
    Object.keys(value.questions).length === 0
  ) {
    return { ok: false, reason: 'unrepresentable', field: 'questions' }
  }

  const questions: SystemOneQuestion[] = []
  for (const [name, raw] of Object.entries(value.questions)) {
    const question = questionFromDocument(name, raw)
    if (!question) return { ok: false, reason: 'unrepresentable', field: name }
    questions.push(question)
  }

  const assets: SystemOneVisualAsset[] = []
  if (value.assets !== undefined) {
    if (!isJsonObject(value.assets)) {
      return { ok: false, reason: 'unrepresentable', field: 'assets' }
    }
    for (const [name, raw] of Object.entries(value.assets)) {
      if (!isJsonObject(raw)) {
        return { ok: false, reason: 'unrepresentable', field: `assets.${name}` }
      }
      if (Object.keys(raw).some((key) => !ASSET_KEYS.has(key))) {
        return { ok: false, reason: 'unrepresentable', field: `assets.${name}` }
      }
      // The builder holds an asset as a file, so an image written inline as
      // base64 has nowhere to go and would be dropped by the conversion.
      if (raw.data_base64 !== undefined && raw.data_base64 !== null) {
        return {
          ok: false,
          reason: 'unrepresentable',
          field: `assets.${name}.data_base64`,
        }
      }
      if (raw.type !== undefined && raw.type !== 'image') {
        return {
          ok: false,
          reason: 'unrepresentable',
          field: `assets.${name}.type`,
        }
      }
      const part = textOrNull(raw.part)
      if (!part) {
        return {
          ok: false,
          reason: 'unrepresentable',
          field: `assets.${name}.part`,
        }
      }
      assets.push({ name, part, file: files.get(part) ?? null })
    }
  }

  return {
    ok: true,
    model: {
      model: value.model,
      state,
      questions,
      assets,
    },
  }
}

/**
 * Reads one question, keeping the presence of every optional field so the
 * builder can write the document back unchanged: an omitted `instructions`
 * stays omitted, an explicit empty string stays empty, and an absent choice
 * `criteria` (which the relay rejects) is carried until the builder supplies
 * options rather than being invented as an empty option set.
 */
function questionFromDocument(
  name: string,
  raw: unknown
): SystemOneQuestion | null {
  if (!isJsonObject(raw)) return null
  if (Object.keys(raw).some((key) => !QUESTION_KEYS.has(key))) return null
  if (raw.instructions !== undefined && raw.instructions !== null) {
    if (typeof raw.instructions !== 'string') return null
  }
  const instructions =
    typeof raw.instructions === 'string' ? raw.instructions : undefined

  switch (raw.type) {
    case 'noul': {
      if (raw.criteria === undefined || raw.criteria === null) {
        return { name, type: 'noul', instructions }
      }
      if (!isJsonObject(raw.criteria)) return null
      if (
        Object.keys(raw.criteria).some(
          (key) => key !== 'true' && key !== 'false'
        )
      ) {
        return null
      }
      const trueCriteria = textOrNull(raw.criteria.true)
      const falseCriteria = textOrNull(raw.criteria.false)
      if (
        (raw.criteria.true !== undefined &&
          raw.criteria.true !== null &&
          trueCriteria === null) ||
        (raw.criteria.false !== undefined &&
          raw.criteria.false !== null &&
          falseCriteria === null)
      ) {
        return null
      }
      return {
        name,
        type: 'noul',
        instructions,
        hasCriteria: true,
        ...(trueCriteria === null ? {} : { trueCriteria }),
        ...(falseCriteria === null ? {} : { falseCriteria }),
      }
    }
    case 'choice': {
      if (
        raw.criteria !== undefined &&
        raw.criteria !== null &&
        !isJsonObject(raw.criteria)
      ) {
        return null
      }
      const options: SystemOneChoiceOption[] = []
      if (isJsonObject(raw.criteria)) {
        for (const [optionName, description] of Object.entries(raw.criteria)) {
          if (description !== null && typeof description !== 'string') {
            return null
          }
          options.push(
            description === null
              ? { name: optionName }
              : { name: optionName, description }
          )
        }
      }
      return { name, type: 'choice', instructions, options }
    }
    case 'score': {
      if (!Array.isArray(raw.criteria)) return null
      if (raw.criteria.some((level) => typeof level !== 'string')) return null
      return {
        name,
        type: 'score',
        instructions,
        levels: raw.criteria as string[],
      }
    }
    case 'box':
      return { name, type: 'box', instructions }
    default:
      return null
  }
}
