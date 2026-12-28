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

import { adjustSyncPrice } from '../models/upstream-price-adjustment'
import { getSyncPriceLines } from '../models/upstream-ratio-sync-helpers'
import './pricing-sync-fixture'

describe('sync price adjustments', () => {
  it('keeps source prices by default and scales only the base amount of legacy prices', () => {
    const source = {
      model_ratio: 3.5,
      completion_ratio: 4,
      cache_ratio: 0,
      audio_ratio: 2,
      audio_completion_ratio: 3,
    }
    expect(adjustSyncPrice(source, 'keep', null)).toEqual({ values: source })
    expect(adjustSyncPrice(source, 'divide', 7)).toEqual({
      values: { ...source, model_ratio: 0.5 },
    })
    expect(adjustSyncPrice(source, 'multiply', 7)).toEqual({
      values: { ...source, model_ratio: 24.5 },
    })
    expect(source.model_ratio).toBe(3.5)
    expect(adjustSyncPrice({ model_price: 0 }, 'divide', 7)).toEqual({
      values: { model_price: 0 },
    })
  })

  it('preserves tier thresholds, explicit zero prices, version prefixes and request multipliers', () => {
    const source =
      'v1:(len <= 128000 ? tier("short", p * 7 + c * 21 + cr * 0) : tier("long", fixed(0.7))) * (header("speed") == "fast" ? 3 : 1)'
    expect(
      adjustSyncPrice(
        { billing_mode: 'tiered_expr', billing_expr: source },
        'divide',
        7
      )
    ).toEqual({
      values: {
        billing_mode: 'tiered_expr',
        billing_expr:
          'v1:(len <= 128000 ? tier("short", p * 1 + c * 3 + cr * 0) : tier("long", fixed(0.09999999999999999))) * (header("speed") == "fast" ? 3 : 1)',
      },
    })
  })

  it('rejects unsupported expressions, invalid rates and overflow without changing source prices', () => {
    for (const rate of [null, 0, -1, Number.NaN, Infinity]) {
      expect(
        adjustSyncPrice({ model_price: 1 }, 'divide', rate)
      ).toHaveProperty('error')
    }
    for (const expr of [
      'max(p * 7, 10)',
      'tier("x", p * 7) + 5',
      'tier("x", p * 7) * max(1, param("factor"))',
    ]) {
      expect(
        adjustSyncPrice(
          { billing_mode: 'tiered_expr', billing_expr: expr },
          'divide',
          7
        )
      ).toHaveProperty('error')
    }
    expect(
      adjustSyncPrice({ model_price: Number.MAX_VALUE }, 'multiply', 7)
    ).toHaveProperty('error')
    expect(
      adjustSyncPrice({ model_price: Number.MIN_VALUE }, 'divide', 7)
    ).toHaveProperty('error')
  })
})

it('shows a positive converted price below display precision without labeling it free', () => {
  const adjusted = adjustSyncPrice({ model_price: 1e-10 }, 'divide', 1e7)
  expect(adjusted.values).toBeDefined()
  expect(getSyncPriceLines(adjusted.values ?? {}, (key) => key)).toEqual([
    { label: 'Per-request', value: '$1e-17' },
  ])
})
