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
import { assert, describe, expect, test } from 'vitest'

import { evaluateBillingExpression } from '../billing-expression/runtime'
import {
  parseVisualBillingDocument,
  serializeVisualBillingDocument,
  visualNodeId,
  type VisualCondition,
} from '../billing-expression/visual'
import { deepSeekExpression } from './billing-expression-fixture'

describe('visual billing document', () => {
  test('adding a condition to per-image pricing keeps image quantity outside the whole pricing tree', () => {
    const document = parseVisualBillingDocument(
      'image_count * tier("image", fixed(0.04))'
    )
    assert(document && document.root.kind === 'tier')
    const original = document.root
    document.root = {
      id: 'priced-condition',
      kind: 'branch',
      condition: {
        id: 'length',
        kind: 'comparison',
        probe: 'len',
        timezone: '',
        operator: '>=',
        value: '100',
      },
      yes: {
        ...original,
        id: 'long',
        origin: undefined,
        label: 'long',
        fixedPrice: '0.1',
      },
      no: original,
    }
    const result = serializeVisualBillingDocument(document)
    assert(result.ok)
    expect(
      evaluateBillingExpression(result.source, {
        imageCount: 3,
        tokens: { len: 100 },
      })
    ).toMatchObject({ status: 'success', cost: 300000 })
    expect(
      evaluateBillingExpression(result.source, {
        imageCount: 3,
        tokens: { len: 0 },
      })
    ).toMatchObject({ status: 'success', cost: 120000 })
  })
  test.each([
    'v1: (tier("image", fixed(0.04))) * image_count',
    'image_count * tier("image", fixed(0.04))',
  ])(
    'editing a per-image price retains the quantity multiplier: %s',
    (source) => {
      const document = parseVisualBillingDocument(source)
      assert(document)
      expect(serializeVisualBillingDocument(document)).toEqual({
        ok: true,
        source,
      })
      assert(document.root.kind === 'tier')
      document.root.fixedPrice = '0.05'
      const updated = serializeVisualBillingDocument(document)
      expect(updated).toEqual({
        ok: true,
        source: source.replace('0.04', '0.05'),
      })
      if (!updated.ok) return
      expect(
        evaluateBillingExpression(updated.source, { imageCount: 3 })
      ).toMatchObject({ status: 'success', cost: 150000 })
    }
  )
  test.each([
    deepSeekExpression,
    `v1:  (hour('Asia/Shanghai') >= 9 ? tier('peak', cr * 0 + p * 3e0 + c * 9) : tier('off', c * 4.5 + p * 1.5))  `,
    '!(weekday("UTC") == 0 || month("UTC") != 9) ? (len < 100 ? tier("short", p * 2 + c * 4) : tier("long", p * 3 + c * 6)) : tier("off", p * 1)',
    'day("UTC") >= 1 && minute("UTC") < 60 ? tier("on", p * 2) : tier("off", p * 0)',
  ])('preserves the entire source without edits: %s', (source) => {
    const document = parseVisualBillingDocument(source)
    assert(document)
    expect(serializeVisualBillingDocument(document)).toEqual({
      ok: true,
      source,
    })
  })

  test('changes only the edited price span, keeping zero cache price, order and escaped labels', () => {
    const source =
      'v1: hour("Asia/Shanghai") >= 9 ? tier("peak", p * 3 + cr * 0.00 + c * 9e0) : tier("off", c * 4.5 + p * 1.5)'
    const document = parseVisualBillingDocument(source)
    assert(document)
    if (document.root.kind !== 'branch' || document.root.yes.kind !== 'tier') {
      throw new Error('Expected peak tier')
    }
    const tier = document.root.yes
    tier.prices[2] = { ...tier.prices[2], value: '10' }
    expect(serializeVisualBillingDocument(document)).toEqual({
      ok: true,
      source: source.replace('c * 9e0', 'c * 10'),
    })
    tier.label = 'peak "quoted" \n'
    const result = serializeVisualBillingDocument(document)
    expect(result.ok).toBe(true)
    if (!result.ok) return
    expect(
      evaluateBillingExpression(result.source, {
        now: new Date('2026-09-07T10:00:00+08:00'),
        tokens: { p: 100, cr: 50, c: 10 },
      })
    ).toMatchObject({ status: 'success', cost: 400, matchedTier: tier.label })
    expect(result.source).toContain('cr * 0.00')
    expect(parseVisualBillingDocument(result.source)).not.toBeNull()
  })

  test.each([
    ['2026-09-07T08:59:00+08:00', 'off_peak', 150],
    ['2026-09-07T09:00:00+08:00', 'peak', 300],
    ['2026-09-07T12:00:00+08:00', 'off_peak', 150],
    ['2026-09-07T14:00:00+08:00', 'peak', 300],
    ['2026-09-07T18:00:00+08:00', 'off_peak', 150],
    ['2026-09-12T10:00:00+08:00', 'off_peak', 150],
  ])('keeps DeepSeek boundaries at %s', (now, matchedTier, cost) => {
    const document = parseVisualBillingDocument(deepSeekExpression)
    assert(document)
    const result = serializeVisualBillingDocument(document)
    if (!result.ok) throw new Error('Expected valid document')
    expect(
      evaluateBillingExpression(result.source, {
        now: new Date(now),
        tokens: { p: 100, c: 0, cr: 0 },
      })
    ).toMatchObject({ status: 'success', matchedTier, cost })
  })

  test('preserves crossing-midnight OR and 24:00 exclusive versus inclusive boundaries after edits', () => {
    const source =
      '(hour("UTC") >= 21 || hour("UTC") < 6) ? tier("night", p * 1) : tier("day", p * 2)'
    const document = parseVisualBillingDocument(source)
    assert(document)
    if (
      document.root.kind !== 'branch' ||
      document.root.condition.kind !== 'any'
    ) {
      throw new Error('Expected range')
    }
    const range = document.root.condition
    const end = range.children[1]
    if (end.kind !== 'comparison') throw new Error('Expected end')
    range.children[1] = { ...end, operator: '<=', value: '6' }
    const inclusive = serializeVisualBillingDocument(document)
    if (!inclusive.ok) throw new Error('Expected valid inclusive end')
    for (const hour of ['00', '06', '21', '23']) {
      expect(
        evaluateBillingExpression(inclusive.source, {
          now: new Date(`2026-09-07T${hour}:00:00Z`),
          tokens: { p: 100 },
        })
      ).toMatchObject({ status: 'success', matchedTier: 'night', cost: 100 })
    }
    document.root.condition = {
      ...range,
      kind: 'all',
      children: [range.children[0], { ...end, value: '24' }],
    }
    const untilMidnight = serializeVisualBillingDocument(document)
    if (!untilMidnight.ok) throw new Error('Expected valid midnight end')
    expect(
      evaluateBillingExpression(untilMidnight.source, {
        now: new Date('2026-09-07T23:59:00Z'),
        tokens: { p: 100 },
      })
    ).toMatchObject({ status: 'success', matchedTier: 'night' })
    expect(
      evaluateBillingExpression(untilMidnight.source, {
        now: new Date('2026-09-08T00:00:00Z'),
        tokens: { p: 100 },
      })
    ).toMatchObject({ status: 'success', matchedTier: 'day' })
  })

  test('retains nested token tiers when replacing a condition with a negated group', () => {
    const document = parseVisualBillingDocument(
      'hour("UTC") >= 9 ? (len < 100 ? tier("short", p * 1) : tier("long", p * 2)) : tier("off", p * 3)'
    )
    assert(document)
    if (document.root.kind !== 'branch') throw new Error('Expected branch')
    document.root.condition = {
      id: visualNodeId(),
      kind: 'not',
      child: {
        id: visualNodeId(),
        kind: 'any',
        children: [
          document.root.condition,
          {
            id: visualNodeId(),
            kind: 'comparison',
            probe: 'weekday',
            timezone: 'UTC',
            operator: '==',
            value: '0',
          },
        ],
      },
    }
    const result = serializeVisualBillingDocument(document)
    if (!result.ok) throw new Error('Expected negated branch')
    expect(
      evaluateBillingExpression(result.source, {
        now: new Date('2026-09-07T08:00:00Z'),
        tokens: { p: 100, len: 200 },
      })
    ).toMatchObject({ status: 'success', matchedTier: 'long', cost: 200 })
    expect(
      evaluateBillingExpression(result.source, {
        now: new Date('2026-09-06T08:00:00Z'),
        tokens: { p: 100, len: 20 },
      })
    ).toMatchObject({ status: 'success', matchedTier: 'off', cost: 300 })
  })

  test('rejects incomplete groups, invalid prices and invalid time bounds without returning partial source', () => {
    const document = parseVisualBillingDocument(deepSeekExpression)
    assert(document)
    if (document.root.kind !== 'branch') throw new Error('Expected branch')
    const condition = document.root.condition
    for (const value of ['', '-1', 'NaN', 'Infinity', '1.5', '25']) {
      document.root.condition = {
        id: visualNodeId(),
        kind: 'comparison',
        probe: 'hour',
        timezone: 'UTC',
        operator: '<',
        value,
      }
      expect(serializeVisualBillingDocument(document)).toMatchObject({
        ok: false,
      })
    }
    document.root.condition = {
      id: visualNodeId(),
      kind: 'all',
      children: [],
    } satisfies VisualCondition
    expect(serializeVisualBillingDocument(document)).toMatchObject({
      ok: false,
    })
    document.root.condition = condition
    if (document.root.yes.kind !== 'tier') throw new Error('Expected peak tier')
    document.root.yes.prices[0].value = ''
    expect(serializeVisualBillingDocument(document)).toMatchObject({
      ok: false,
    })
    expect(document.source).toBe(deepSeekExpression)
    expect(
      parseVisualBillingDocument(
        'hour("UTC") > 9 ? max(p * 2, 1) : tier("off", p * 1)'
      )
    ).toBeNull()
  })
})
