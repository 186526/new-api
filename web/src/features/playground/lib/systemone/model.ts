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
/** The visual question model both editors build and read. */
import type { SystemOneJsonObject } from './json'

export const SYSTEM_ONE_QUESTION_TYPES = [
  'noul',
  'choice',
  'score',
  'box',
] as const

export type SystemOneQuestionType = (typeof SYSTEM_ONE_QUESTION_TYPES)[number]

export type SystemOneChoiceOption = {
  name: string
  /** Absent when the document wrote the option with no description at all. */
  description?: string
}

/** What the visual builder knows about one question beyond its fields. */
type SystemOneQuestionBase = {
  name: string
  /** Absent when the document omitted `instructions` entirely. */
  instructions?: string
}

export type SystemOneQuestion =
  | (SystemOneQuestionBase & {
      type: 'noul'
      trueCriteria?: string
      falseCriteria?: string
      /** True when the document wrote `criteria`, even as an empty object. */
      hasCriteria?: boolean
    })
  | (SystemOneQuestionBase & {
      type: 'choice'
      options: SystemOneChoiceOption[]
    })
  | (SystemOneQuestionBase & {
      type: 'score'
      levels: string[]
    })
  | (SystemOneQuestionBase & {
      type: 'box'
    })

/** An image the request attaches; `part` is the multipart field name it uses. */
export type SystemOneVisualAsset = {
  name: string
  part: string
  file: File | null
}

/**
 * One value of `state`, held in the shape the document wrote it: a string stays
 * a string even when it spells JSON, an object stays an object. Reading the
 * text back into a field is `stateToText`, which is exact for all three.
 */
export type SystemOneState =
  | { kind: 'string'; text: string }
  | { kind: 'json'; value: SystemOneJsonObject | unknown[] }

export type SystemOneVisualModel = {
  model: string
  state: SystemOneState
  questions: SystemOneQuestion[]
  assets: SystemOneVisualAsset[]
}

export type VisualConversion =
  | { ok: true; model: SystemOneVisualModel }
  | { ok: false; reason: 'unrepresentable'; field: string }
