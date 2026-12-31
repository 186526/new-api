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
import { it, expect } from 'vitest'

import { decisionDocument, decisionResult } from '../decision-document'
import { SYSTEM_ONE_PRESETS } from '../systemone-schema'

it('keeps duplicate names and typed choice probabilities distinct', () => {
  const answers = [
    { name: 'q', type: 'predicate', probability: 0.8 },
    {
      name: 'q',
      type: 'choice',
      choice: true,
      probabilities: [
        { value: true, probability: 0.9 },
        { value: 'true', probability: 0.1 },
      ],
    },
  ]
  const rendered = decisionResult({ answers }, {})
  expect(rendered?.answers).toMatchObject([
    { name: '1 q', answer: { value: 0.8 } },
    {
      name: '2 q',
      answer: {
        choice: 'true',
        probabilities: [
          { name: 'true', value: 0.9 },
          { name: '"true"', value: 0.1 },
        ],
      },
    },
  ])
})

it('writes provider image blocks and level labels without renumbering', () => {
  const draft = {
    model: 'alias',
    text: 'test',
    images: ['data:image/png;base64,YQ=='],
    questions: SYSTEM_ONE_PRESETS[0].model.questions,
  }
  const openai = decisionDocument('openai_decisions', draft)
  expect(openai.input).toEqual([
    {
      role: 'user',
      content: [
        { type: 'input_text', text: 'test' },
        { type: 'input_image', image_url: draft.images[0] },
      ],
    },
  ])
  expect(openai.questions).toMatchObject([
    { type: 'choice' },
    {
      type: 'score',
      levels: [
        { label: 'unsure' },
        { label: 'fairly sure' },
        { label: 'certain' },
      ],
    },
  ])
  const gemini = decisionDocument('gemini_decisions', draft)
  expect(gemini.input).toEqual([
    { type: 'text', text: 'test' },
    { type: 'image', mime_type: 'image/png', data: 'YQ==' },
  ])
  expect(
    decisionResult(
      {
        answers: {},
        usage: { total_input_tokens: 20, total_output_tokens: 1 },
      },
      gemini
    )
  ).toMatchObject({ inputTokens: 20, outputTokens: 1 })
})
