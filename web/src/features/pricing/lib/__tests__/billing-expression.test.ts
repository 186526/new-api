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
import { createInstance } from 'i18next'
import { assert, afterEach, describe, expect, test, vi } from 'vitest'

import { getTieredBillingSummary } from '@/features/usage-logs/lib/format'
import zh from '@/i18n/locales/zh.json'

import contract from '../../../../../../pkg/billingexpr/testdata/frontend_simulation.json'
import {
  combineBillingExpr,
  splitBillingExprAndRequestRules,
} from '../billing-expr'
import { formatBillingCondition } from '../billing-expression/condition-display'
import { readTokenTierChain } from '../billing-expression/display'
import { compileBillingExpression } from '../billing-expression/parser'
import {
  evaluateBillingExpression,
  timeInBillingZone,
} from '../billing-expression/runtime'
import type { TokenVariable } from '../billing-expression/types'
import {
  parseVisualBillingDocument,
  serializeVisualBillingDocument,
} from '../billing-expression/visual'
import {
  buildEstimatorTokens,
  evalExprLocally,
  generateExprFromVisualConfig,
  tryParseVisualConfig,
  type ExtraTokenValues,
} from '../tier-expr'
import { peakCondition, deepSeekExpression } from './billing-expression-fixture'

const extras: ExtraTokenValues = {
  cacheReadTokens: 100,
  cacheCreateTokens: 0,
  cacheCreate1hTokens: 0,
  cacheCreate12hTokens: 0,
  imageTokens: 0,
  imageOutputTokens: 0,
  imageCacheTokens: 0,
  audioInputTokens: 0,
  audioOutputTokens: 0,
}

test('parses a 12-hour cache write price and regenerates the expression unchanged', () => {
  const source =
    'tier("base", p * 10 + c * 40 + cr * 1 + cc * 12.5 + cc12h * 25)'
  const config = tryParseVisualConfig(source)
  assert(config)
  expect(config.tiers[0]).toMatchObject({
    cache_create_unit_cost: 12.5,
    cache_create_12h_unit_cost: 25,
  })
  expect(generateExprFromVisualConfig(config)).toBe(source)
})

test('estimates long-lived cache writes at their own price, at the cc price fallback, or free when cc is unpriced', () => {
  const source =
    'len <= 2000 ? tier("short", p * 10 + c * 40 + cr * 1 + cc * 12.5 + cc12h * 25) : tier("long", p * 20 + c * 80 + cr * 2 + cc * 25 + cc12h * 50)'
  const tokens = {
    ...extras,
    cacheCreateTokens: 200,
    cacheCreate12hTokens: 300,
  }
  expect(buildEstimatorTokens(1000, 100, tokens, source)).toMatchObject({
    len: 1600,
    cc: 200,
    cc12h: 300,
  })
  expect(evalExprLocally(source, 1000, 100, tokens)).toEqual({
    cost: 24100,
    matchedTier: 'short',
    error: null,
  })
  expect(
    evalExprLocally(source, 1000, 100, { ...tokens, cacheCreate12hTokens: 950 })
  ).toMatchObject({ cost: 80700, matchedTier: 'long' })

  const ccOnly = 'tier("base", p * 10 + c * 50 + cr * 1 + cc * 12.5)'
  const twelveHours = { ...tokens, cacheCreate12hTokens: 1000 }
  const oneHour = {
    ...extras,
    cacheCreateTokens: 200,
    cacheCreate1hTokens: 1000,
  }
  expect(evalExprLocally(ccOnly, 1000, 100, twelveHours).cost).toBe(42600)
  expect(
    evalExprLocally(
      'tier("base", p * 10 + c * 50 + cr * 1 + cc * 12.5 + cc12h * 25)',
      1000,
      100,
      twelveHours
    ).cost
  ).toBe(42600)
  expect(evalExprLocally(ccOnly, 1000, 100, oneHour).cost).toBe(37600)
  expect(
    evalExprLocally(
      'tier("base", p * 10 + c * 50 + cr * 1 + cc * 12.5 + cc1h * 20)',
      1000,
      100,
      oneHour
    ).cost
  ).toBe(37600)
  expect(
    evalExprLocally('tier("base", p * 10 + c * 50)', 1000, 100, {
      ...oneHour,
      cacheCreate12hTokens: 1000,
    }).cost
  ).toBe(15000)
})

test('evaluates and round-trips separate image cache prices including an explicit zero', () => {
  const source =
    'tier("standard", p * 5 + cr * 1.25 + img * 8 + img_cr * 2 + c * 30)'
  const document = parseVisualBillingDocument(source)
  expect(
    buildEstimatorTokens(
      300,
      100,
      {
        ...extras,
        cacheReadTokens: 100,
        imageTokens: 400,
        imageCacheTokens: 200,
      },
      source
    ).len
  ).toBe(1000)
  assert(document)
  const regenerated = serializeVisualBillingDocument(document)
  assert(regenerated.ok)
  expect(
    evaluateBillingExpression(regenerated.source, {
      tokens: { p: 300, cr: 100, img: 400, img_cr: 200, c: 100, len: 1000 },
    })
  ).toMatchObject({ status: 'success', cost: 8225, matchedTier: 'standard' })
  expect(
    evalExprLocally(source, 300, 100, {
      ...extras,
      cacheReadTokens: 100,
      imageTokens: 400,
      imageCacheTokens: 200,
    })
  ).toMatchObject({ cost: 8225, error: null })
  const freeCache = parseVisualBillingDocument(
    source.replace('img_cr * 2', 'img_cr * 0')
  )
  assert(freeCache)
  const freeResult = serializeVisualBillingDocument(freeCache)
  assert(freeResult.ok)
  expect(freeResult.source).toContain('img_cr * 0')
})

afterEach(() => vi.useRealTimers())

describe('local billing expression evaluation', () => {
  test('evaluates request prices without token inputs and retains an explicit zero price', () => {
    expect(
      evaluateBillingExpression('tier("request", fixed(0.01))')
    ).toMatchObject({
      status: 'success',
      cost: 10000,
      billingUnit: 'request',
      fixedPrice: 0.01,
    })
    expect(evaluateBillingExpression('tier("free", fixed(0))')).toMatchObject({
      status: 'success',
      cost: 0,
      billingUnit: 'request',
      fixedPrice: 0,
    })
  })
  test('preserves mixed fixed and token leaves through an unedited visual round trip', () => {
    const source =
      'v1:len <= 32000 ? tier(\'short\', fixed(0.0100)) : tier("long", p * 2 + c * 8)'
    const document = parseVisualBillingDocument(source)
    assert(document)
    expect(serializeVisualBillingDocument(document)).toEqual({
      ok: true,
      source,
    })
  })
  test('localizes peak and complement conditions without exposing source code', async () => {
    const translations = createInstance()
    await translations.init({ lng: 'zh', resources: { zh } })
    expect(formatBillingCondition(peakCondition, translations.t, 'zh')).toBe(
      '周一至周五 09:00至12:00或14:00至18:00（Asia/Shanghai）'
    )
    expect(
      formatBillingCondition(`!(${peakCondition})`, translations.t, 'zh')
    ).toBe('周一至周五 09:00至12:00或14:00至18:00以外的时段（Asia/Shanghai）')
  })
  test.each([
    ['zhCN', 'weekday("UTC") == 1', '周一 (UTC)'],
    ['zhTW', 'weekday("UTC") == 1', '週一 (UTC)'],
    ['zhCN', 'len > 32000', 'Full input length > 32,000'],
    ['zhTW', 'len > 32000', 'Full input length > 32,000'],
  ])(
    'formats %s condition %s without falling back to source',
    async (language, source, expected) => {
      const translations = createInstance()
      await translations.init({
        lng: 'en',
        resources: { en: { translation: {} } },
      })
      expect(formatBillingCondition(source, translations.t, language)).toBe(
        expected
      )
    }
  )
  test('keeps log prices tied to the recorded tier regardless of the current time', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-09-07T10:00:00+08:00'))
    const log = {
      billing_mode: 'tiered_expr',
      expr_b64: btoa(deepSeekExpression),
      matched_tier: 'off_peak',
    }
    expect(getTieredBillingSummary(log)?.tier.inputPrice).toBe(1.5)
    expect(
      getTieredBillingSummary({ ...log, matched_tier: 'missing' })
    ).toBeNull()
  })

  test('preserves quoted operators while splitting and recombining request rules', () => {
    const base = 'tier("name ( * )", p * 2 + c * 8)'
    const rules = '(header("x-rule") == "a * b" ? 2 : 1)'
    expect(
      splitBillingExprAndRequestRules(combineBillingExpr(base, rules))
    ).toEqual({ billingExpr: base, requestRuleExpr: rules })
  })
  test.each(contract)('agrees with the Go engine: $name', (fixture) => {
    const result = evaluateBillingExpression(fixture.expression, {
      imageCount: fixture.imageCount,
      tokens: fixture.tokens as Partial<Record<TokenVariable, number>>,
      request: {
        body: fixture.body ?? {},
        headers: fixture.headers as Record<string, string> | undefined,
      },
      usage: fixture.usage,
    })
    expect(result.status).toBe('success')
    if (result.status !== 'success') return
    expect(result.cost).toBeCloseTo(fixture.cost, 9)
    expect(result.matchedTier).toBe(fixture.tier)
    if (fixture.billingUnit) {
      expect(result.billingUnit).toBe(fixture.billingUnit)
      expect(result.fixedPrice).toBe(fixture.fixedPrice)
    }
    expect(result.requestRules.map((rule) => rule.multiplier)).toEqual(
      fixture.multipliers ?? []
    )
    expect(result.requestRules.map((rule) => rule.matched)).toEqual(
      fixture.matched ?? []
    )
    if (fixture.displayTiers) {
      const compiled = compileBillingExpression(fixture.expression)
      assert(compiled.status === 'ready')
      expect(readTokenTierChain(compiled.ast)).toEqual(fixture.displayTiers)
    }
  })

  test('does not summarize unrelated nonlinear input expressions as audio prices', () => {
    const compiled = compileBillingExpression(
      'tier("audio", max(len - cr, 0) * 2 + ai * 4)'
    )
    assert(compiled.status === 'ready')
    expect(readTokenTierChain(compiled.ast)).toBeNull()
  })

  test('distinguishes unknown requests from explicitly empty requests', () => {
    const expression = 'param("priority") == nil ? 2 : 3'
    expect(evaluateBillingExpression(expression).status).toBe('missing_context')
    expect(
      evaluateBillingExpression(expression, { request: {} })
    ).toMatchObject({ status: 'success', cost: 2 })
  })

  test.each([
    ['globalThis.process', 'unsupported'],
    ['tier("bad", p * 1e999)', 'invalid'],
    ['v2:tier("base", 1)', 'unsupported'],
    ['tier("bad", -1)', 'invalid'],
    ['1 / 0', 'invalid'],
    ['tier("base", 1) +', 'invalid'],
    ['param("items.#(price>1)")', 'unsupported'],
    ['param("n") + 1', 'invalid'],
    ['param("n") % 2', 'invalid'],
    ['9007199254740993', 'unsupported'],
  ])(
    'reports %s as %s without a successful zero fallback',
    (expression, status) => {
      const result = evaluateBillingExpression(expression, {
        request: { body: { n: '2' } },
      })
      expect(result.status).toBe(status)
      expect(result).not.toHaveProperty('cost')
    }
  )

  test('recognizes real variable dependencies without scanning strings', () => {
    const result = compileBillingExpression('tier("cr weekday", p * 2 + c * 3)')
    expect(result.status).toBe('ready')
    if (result.status !== 'ready') return
    expect([...result.variables]).toEqual(['p', 'c'])
    expect([...result.functions]).toEqual(['tier'])
  })

  test('keeps legacy normalized tokens while accepting a full context length override', () => {
    const expression =
      'len < 2000 ? tier("short", p * 2 + cr * 0.1) : tier("long", p * 4 + cr * 0.2)'
    expect(evalExprLocally(expression, 1000, 0, extras)).toMatchObject({
      cost: 2010,
      matchedTier: 'short',
    })
    expect(
      evalExprLocally(expression, 1000, 0, extras, { tokens: { len: 2500 } })
    ).toMatchObject({ cost: 4020, matchedTier: 'long' })
  })

  test.each([
    [
      '2026-01-31T16:05:00Z',
      'Asia/Shanghai',
      { hour: 0, minute: 5, weekday: 0, month: 2, day: 1 },
    ],
    [
      '2026-03-08T06:59:00Z',
      'America/New_York',
      { hour: 1, minute: 59, weekday: 0, month: 3, day: 8 },
    ],
    [
      '2026-03-08T07:00:00Z',
      'America/New_York',
      { hour: 3, minute: 0, weekday: 0, month: 3, day: 8 },
    ],
    [
      '2026-09-07T01:02:00Z',
      '',
      { hour: 1, minute: 2, weekday: 1, month: 9, day: 7 },
    ],
    [
      '2026-09-07T01:02:00Z',
      'Invalid/Zone',
      { hour: 1, minute: 2, weekday: 1, month: 9, day: 7 },
    ],
  ])('resolves the full local date at %s in %s', (now, zone, expected) => {
    expect(timeInBillingZone(new Date(now), zone)).toEqual(expected)
  })
  test.each([
    ['2026-09-07T08:59:59+08:00', 'off_peak', 1955],
    ['2026-09-07T09:00:00+08:00', 'peak', 3910],
    ['2026-09-07T11:59:59+08:00', 'peak', 3910],
    ['2026-09-07T12:00:00+08:00', 'off_peak', 1955],
    ['2026-09-07T14:00:00+08:00', 'peak', 3910],
    ['2026-09-07T17:59:59+08:00', 'peak', 3910],
    ['2026-09-07T18:00:00+08:00', 'off_peak', 1955],
    ['2026-09-12T10:00:00+08:00', 'off_peak', 1955],
    ['2026-09-13T10:00:00+08:00', 'off_peak', 1955],
  ])(
    'selects %s as %s without a missing time function',
    (now, matchedTier, cost) => {
      vi.useFakeTimers()
      vi.setSystemTime(new Date(now))
      expect(evalExprLocally(deepSeekExpression, 1000, 100, extras)).toEqual({
        cost,
        matchedTier,
        error: null,
      })
    }
  )
})
