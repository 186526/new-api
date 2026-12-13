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

import { parseAnswered } from '../systemone-schema'

function response(answers: Record<string, unknown>) {
  return {
    model: 'jev-stable',
    answers,
    usage: { input_tokens: 11, output_tokens: 2 },
  }
}

const noul = (value: number) => ({ type: 'noul', noul: value })

describe('parseAnswered against the submitted document', () => {
  it('lists the answers in the order the submitted questions were written', () => {
    const answered = parseAnswered(
      response({ second: noul(0.2), first: noul(0.9) }),
      { questions: { first: { type: 'noul' }, second: { type: 'noul' } } }
    )

    expect(answered?.answers.map((entry) => entry.name)).toEqual([
      'first',
      'second',
    ])
  })

  it('appends an answer whose question the submitted document does not name', () => {
    const answered = parseAnswered(
      response({ extra: noul(0.4), first: noul(0.9) }),
      { questions: { first: { type: 'noul' } } }
    )

    expect(answered?.answers.map((entry) => entry.name)).toEqual([
      'first',
      'extra',
    ])
  })

  it('keeps the response order when no submitted document is passed', () => {
    const answered = parseAnswered(
      response({ second: noul(0.2), first: noul(0.9) })
    )

    expect(answered?.answers.map((entry) => entry.name)).toEqual([
      'second',
      'first',
    ])
  })

  it('carries the instruction the submitted question was sent with', () => {
    const answered = parseAnswered(response({ verdict: noul(0.8) }), {
      questions: {
        verdict: { type: 'noul', instructions: 'Is the queue lossy?' },
      },
    })

    expect(answered?.answers[0].instructions).toBe('Is the queue lossy?')
  })

  it('writes a structured instruction out as JSON text', () => {
    const instructions = { what: 'Find the mug', examples: ['the red one'] }
    const answered = parseAnswered(response({ mug: noul(0.8) }), {
      questions: { mug: { type: 'box', instructions } },
    })

    expect(answered?.answers[0].instructions).toBe(JSON.stringify(instructions))
  })

  it('leaves the instruction unset when the submitted question had none', () => {
    const answered = parseAnswered(response({ verdict: noul(0.8) }), {
      questions: { verdict: { type: 'noul' } },
    })

    expect(answered?.answers[0].instructions).toBeUndefined()
  })

  it('takes the score range from the submitted criteria, not the probabilities', () => {
    const answered = parseAnswered(
      response({
        confidence: { type: 'score', score: 1, probabilities: { '1': 0.6 } },
      }),
      {
        questions: {
          confidence: {
            type: 'score',
            criteria: ['unsure', 'fairly sure', 'certain'],
          },
        },
      }
    )

    expect(answered?.answers[0]).toMatchObject({
      name: 'confidence',
      levelCount: 3,
    })
  })

  it('leaves the score range unset when the submitted criteria is not a list', () => {
    const answered = parseAnswered(
      response({ confidence: { type: 'score', score: 1 } }),
      { questions: { confidence: { type: 'score', criteria: { a: 'x' } } } }
    )

    expect(answered?.answers[0].levelCount).toBeUndefined()
  })

  it('keeps a structured legend label readable', () => {
    const answered = parseAnswered(
      response({
        confidence: {
          type: 'score',
          score: 0,
          legend: {
            '0': { what: 'unsure', examples: ['a guess'] },
            '1': 'fairly sure',
          },
        },
      }),
      { questions: { confidence: { type: 'score' } } }
    )

    expect(answered?.answers[0].answer).toMatchObject({
      legend: [
        { level: '0', label: 'unsure: a guess' },
        { level: '1', label: 'fairly sure' },
      ],
    })
  })

  it('keeps a legend level whose value is not a lossless label', () => {
    const answered = parseAnswered(
      response({
        confidence: {
          type: 'score',
          score: 2,
          legend: {
            '0': [],
            '1': { description: 'medium' },
            '2': { what: 'high', exception: 'late' },
            '3': { description: 'critical', examples: ['full'] },
          },
        },
      })
    )

    expect(answered?.answers[0].answer).toMatchObject({
      legend: [
        { level: '0', label: '[]' },
        { level: '1', label: '{"description":"medium"}' },
        { level: '2', label: '{"what":"high","exception":"late"}' },
        { level: '3', label: '{"description":"critical","examples":["full"]}' },
      ],
    })
  })

  it('orders score probabilities by level rather than by probability', () => {
    const answered = parseAnswered(
      response({
        confidence: {
          type: 'score',
          score: 0,
          probabilities: { '2': 0.1, '0': 0.6, '1': 0.3 },
        },
      }),
      { questions: { confidence: { type: 'score' } } }
    )

    expect(answered?.answers[0].answer).toMatchObject({
      probabilities: [
        { name: '0', value: 0.6 },
        { name: '1', value: 0.3 },
        { name: '2', value: 0.1 },
      ],
    })
  })

  it('does not let an empty probability key stand in for level 0', () => {
    // `Number('')` is 0, so a bare `Number` read would sort the empty key into
    // level 0's place and put it before the real `"0"` entry.
    const answered = parseAnswered(
      response({
        confidence: {
          type: 'score',
          score: 0,
          probabilities: { '': 0.2, '0': 0.6, '1': 0.2 },
        },
      }),
      { questions: { confidence: { type: 'score' } } }
    )

    expect(answered?.answers[0].answer).toMatchObject({
      probabilities: [
        { name: '0', value: 0.6 },
        { name: '1', value: 0.2 },
        { name: '', value: 0.2 },
      ],
    })
  })

  it('does not let a blank probability key stand in for level 0', () => {
    // A blank key is a number only through `Number`, which reads it as 0; it
    // would then sort level 1 behind level 0 instead of after every level.
    const answered = parseAnswered(
      response({
        confidence: {
          type: 'score',
          score: 0,
          probabilities: { ' ': 0.2, '0': 0.5, '1': 0.3 },
        },
      }),
      { questions: { confidence: { type: 'score' } } }
    )

    expect(answered?.answers[0].answer).toMatchObject({
      probabilities: [
        { name: '0', value: 0.5 },
        { name: '1', value: 0.3 },
        { name: ' ', value: 0.2 },
      ],
    })
  })

  it('orders choice probabilities by probability', () => {
    const answered = parseAnswered(
      response({
        verdict: {
          type: 'choice',
          choice: 'high',
          probabilities: { low: 0.2, high: 0.7 },
        },
      })
    )

    expect(answered?.answers[0].answer).toMatchObject({
      probabilities: [
        { name: 'high', value: 0.7 },
        { name: 'low', value: 0.2 },
      ],
    })
  })

  it('carries every submitted choice option beside a partially scored response', () => {
    const answered = parseAnswered(
      response({
        decision: {
          type: 'choice',
          choice: 'returns',
          probabilities: { returns: 1, shipping: 0 },
        },
      }),
      {
        questions: {
          decision: {
            type: 'choice',
            criteria: {
              returns: 'Send it back.',
              shipping: 'Ship it again.',
              billing: 'Fix the charge.',
            },
          },
        },
      }
    )

    // The response scored two of the three submitted options; the card needs
    // the submitted names to show `billing` rather than silently drop it.
    expect(answered?.answers[0].choiceOptions).toEqual([
      'returns',
      'shipping',
      'billing',
    ])
    expect(answered?.answers[0].answer).toMatchObject({
      probabilities: [
        { name: 'returns', value: 1 },
        { name: 'shipping', value: 0 },
      ],
    })
  })

  it('does not invent choice options for a response with no submitted document', () => {
    const answered = parseAnswered(
      response({
        decision: {
          type: 'choice',
          choice: 'high',
          probabilities: { high: 0.7, low: 0.2 },
        },
      })
    )

    expect(answered?.answers[0].choiceOptions).toBeUndefined()
  })

  it('leaves choice options unset when the submitted criteria is not an object', () => {
    const answered = parseAnswered(
      response({ decision: { type: 'choice', choice: 'a' } }),
      { questions: { decision: { type: 'choice', criteria: ['a', 'b'] } } }
    )

    expect(answered?.answers[0].choiceOptions).toBeUndefined()
  })

  it('drops a probability that is not a number and keeps a missing confidence null', () => {
    const answered = parseAnswered(
      response({
        confidence: {
          type: 'score',
          score: 0,
          probabilities: { '0': 0.5, '1': 'n/a' },
        },
      })
    )

    expect(answered?.answers[0].answer).toMatchObject({
      confidence: null,
      probabilities: [{ name: '0', value: 0.5 }],
    })
  })

  it('skips an answer whose shape this build does not know', () => {
    const answered = parseAnswered(
      response({
        ranking: { type: 'ranking', order: ['a'] },
        verdict: noul(0.8),
      })
    )

    expect(answered?.answers.map((entry) => entry.name)).toEqual(['verdict'])
  })
})

describe('parseAnswered unit values', () => {
  it('holds a probability written outside 0..1 to the nearest bound', () => {
    const answered = parseAnswered(
      response({
        verdict: {
          type: 'choice',
          choice: 'high',
          probabilities: { high: 1.4, low: -0.2 },
        },
      })
    )

    expect(answered?.answers[0].answer).toMatchObject({
      probabilities: [
        { name: 'high', value: 1 },
        { name: 'low', value: 0 },
      ],
    })
  })

  it('holds a confidence written outside 0..1 to the nearest bound', () => {
    const answered = parseAnswered(
      response({ verdict: { type: 'noul', noul: 0.3, confidence: 3 } })
    )

    expect(answered?.answers[0].answer).toMatchObject({ confidence: 1 })
  })

  it('holds a noul probability written outside 0..1 to the nearest bound', () => {
    const answered = parseAnswered(response({ verdict: noul(1.7) }))

    expect(answered?.answers[0].answer).toMatchObject({ value: 1 })
  })

  it('keeps a score and a box edge as reported', () => {
    // A score is a level index and a box edge is a fraction of the image, so
    // neither is held to the unit range the probabilities use.
    const scored = parseAnswered(
      response({
        confidence: { type: 'score', score: 2, confidence: 0.4 },
        item: {
          type: 'box',
          top: 0.25,
          bottom: 1.25,
          left: 0.1,
          right: 0.6,
        },
      })
    )

    expect(scored?.answers[0].answer).toMatchObject({ score: 2 })
    expect(scored?.answers[1].answer).toMatchObject({
      box: { top: 0.25, bottom: 1.25, left: 0.1, right: 0.6 },
    })
  })
})
