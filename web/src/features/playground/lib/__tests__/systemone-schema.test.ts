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
import { describe, expect, it } from 'vitest'
import i18next from 'i18next'

import {
  SYSTEM_ONE_REQUEST_PART,
  documentToVisual,
  problemText,
  problemsByName,
  systemOneProblems,
  validateSystemOneDocument,
  visualModelProblems,
  visualToDocument,
  type SystemOneJsonObject,
  type SystemOneVisualModel,
} from '../systemone-schema'

const files = new Map<string, File>()

/** The review's round trip: the document, the builder, the document again. */
function roundTrip(document: SystemOneJsonObject): SystemOneJsonObject {
  const converted = documentToVisual(document, files)
  if (!converted.ok) throw new Error(`conversion refused: ${converted.field}`)
  return visualToDocument(converted.model)
}

function modelWith(overrides: Partial<SystemOneVisualModel>): SystemOneVisualModel {
  return {
    model: 'jev-latest',
    state: { kind: 'string', text: 'anything' },
    questions: [],
    assets: [],
    ...overrides,
  }
}

describe('System One visual/JSON round trip', () => {
  it('keeps a state string that spells JSON a string', () => {
    const document = {
      model: 'jev-latest',
      state: '{"a":1}',
      questions: { q: { type: 'box', instructions: 'Where?' } },
    }

    expect(roundTrip(document)).toEqual(document)
    expect(roundTrip(document).state).toBe('{"a":1}')
  })

  it('keeps an empty choice description an empty string rather than null', () => {
    const document = {
      model: 'jev-latest',
      state: 'x',
      questions: {
        q: {
          type: 'choice',
          instructions: 'Which?',
          criteria: { a: '', b: 'kept' },
        },
      },
    }

    expect(roundTrip(document)).toEqual(document)
  })

  it('keeps an explicitly empty instructions field', () => {
    const document = {
      model: 'jev-latest',
      state: 'x',
      questions: { q: { type: 'box', instructions: '' } },
    }

    const result = roundTrip(document)
    expect(result).toEqual(document)
    const question = (result.questions as Record<string, SystemOneJsonObject>).q
    expect('instructions' in question).toBe(true)
  })

  it('writes the fields the builder holds, including a cleared instruction', () => {
    const model = modelWith({
      questions: [
        { name: 'q', type: 'box', instructions: '' },
        {
          name: 'c',
          type: 'choice',
          instructions: 'Which?',
          options: [{ name: 'a', description: '' }],
        },
      ],
    })

    const document = visualToDocument(model)
    expect(document.questions).toEqual({
      q: { type: 'box', instructions: '' },
      c: { type: 'choice', instructions: 'Which?', criteria: { a: '' } },
    })
  })

  it('refuses a part named like the document part from either editor', () => {
    const model = modelWith({
      assets: [
        { name: 'page', part: SYSTEM_ONE_REQUEST_PART, file: null },
      ],
    })

    // The visual editor's document, and the same field written by hand with
    // padding: both reach the one rule in `validateAsset`.
    const fromBuilder = systemOneProblems(
      visualToDocument(model),
      model.assets,
      { longContext: false, imagesEnabled: true }
    )
    const fromHand = validateSystemOneDocument(
      {
        model: 'jev-latest',
        state: 'anything',
        questions: { page: { type: 'box', instructions: 'Where?' } },
        assets: { page: { part: ` ${SYSTEM_ONE_REQUEST_PART} ` } },
      },
      { longContext: false, imagesEnabled: true }
    )

    for (const problems of [fromBuilder, fromHand]) {
      const reserved = problems.filter((item) =>
        item.message.includes('is reserved for the document')
      )
      expect(reserved).toHaveLength(1)
      expect(reserved[0].loc).toEqual(['assets', 'page', 'part'])
      expect(
        problemText(reserved[0], (key, values) =>
          values ? i18next.t(key, values) : i18next.t(key)
        )
      ).toBe(
        `"${SYSTEM_ONE_REQUEST_PART}" is reserved for the document. Use another part name.`
      )
    }
  })

  it('reports a blank question name where the global alert can show it', () => {
    const model = modelWith({
      questions: [{ name: '  ', type: 'box', instructions: 'Where?' }],
    })

    const problem = visualModelProblems(model)[0]
    expect(problem.message).toBe('Every question needs a name.')
    // No second segment: the builder looks card messages up by name, and there
    // is no name, so the message must stay reachable outside the card.
    expect(problem.loc).toEqual(['questions'])
  })

  it('groups a padded name under the same key the card looks up', () => {
    const problems = problemsByName(
      [
        {
          loc: ['questions', 'x ', 'criteria'],
          message: 'At least one level is required.',
          type: 'too_short',
        },
      ],
      'questions'
    )

    expect(problems.get('x')).toHaveLength(1)
  })

  it('keeps a blank question name from sending', () => {
    const document = visualToDocument(
      modelWith({
        questions: [{ name: '  ', type: 'box', instructions: 'Where?' }],
      })
    )

    const problems = systemOneProblems(document, [], {
      longContext: false,
      imagesEnabled: false,
    })
    expect(problems.length).toBeGreaterThan(0)
  })
})
