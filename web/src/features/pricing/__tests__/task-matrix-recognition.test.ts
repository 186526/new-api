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
import assert from 'node:assert/strict'

import { describe, test } from 'vitest'

import { evaluateBillingExpression } from '../lib/billing-expression/runtime'
import {
  generateTaskExprFromConfig,
  taskMatrixToTiers,
  tryParseTaskMatrixConfig,
} from '../lib/task-expr'
import type { BillingUsageSchema } from '../types'
import { singleEnumSchema, numberOnlySchema } from './task-matrix-fixture'

describe('task matrix recognition rejection matrix', () => {
  test('rejects expressions outside the task tier grammar', () => {
    assert.equal(
      tryParseTaskMatrixConfig('u("seconds") * 0.4', singleEnumSchema),
      null
    )
    assert.equal(
      tryParseTaskMatrixConfig(
        'u("seconds") > 30 ? tier("long", u("seconds") * 0.3) : tier("short", u("seconds") * 0.4)',
        singleEnumSchema
      ),
      null
    )
    assert.equal(
      tryParseTaskMatrixConfig(
        'price("base", u("seconds") * 0.4)',
        singleEnumSchema
      ),
      null
    )
  })

  test('rejects a tier priced only by undeclared usage fields', () => {
    assert.equal(
      tryParseTaskMatrixConfig(
        'tier("base", u("unknown") * 0.4)',
        singleEnumSchema
      ),
      null
    )
    assert.equal(
      tryParseTaskMatrixConfig(
        'u("unknown") == 1 ? tier("one", u("seconds") * 0.8) : tier("base", u("seconds") * 0.4)',
        singleEnumSchema
      ),
      null
    )
  })

  test('drops the price of a count the narrowed profile no longer declares', () => {
    // Seedream 4.5 now declares only images above 1.5K; plugins keep reporting the dropped count as zero.
    const schema: BillingUsageSchema = {
      images_above_1_5k: { type: 'number', unit: 'count' },
      input_images: { type: 'number', unit: 'count' },
    }
    const expression =
      'tier("base", u("images_up_to_1_5k") * 0.2 + u("images_above_1_5k") * 0.22 + u("input_images") * 0)'
    const matrix = tryParseTaskMatrixConfig(expression, schema)
    assert.deepEqual(
      matrix?.rows.map((row) => row.unitPrices),
      [{ images_above_1_5k: 0.22, input_images: 0 }]
    )
  })

  test('skips a tier that requires a dropped boolean fact to be true', () => {
    const matrix = tryParseTaskMatrixConfig(
      'u("layer_decomposition") == true ? tier("layers", u("seconds") * 0.8) : tier("base", u("seconds") * 0.4)',
      singleEnumSchema
    )
    assert.deepEqual(
      matrix?.rows.map((row) => row.unitPrices.seconds),
      [0.4, 0.4]
    )
  })

  test('keeps the first tier per remaining combination when the profile drops an enum', () => {
    // Seedance 1.0 pro no longer declares video_input; the plugin keeps reporting "none".
    const schema: BillingUsageSchema = {
      tokens: { type: 'number', unit: 'token' },
      resolution: { enum: ['480p', '720p', '1080p'] },
    }
    const expression = [
      'u("resolution") == "480p" && u("video_input") == "none" ? tier("480p·none", u("tokens") * 2 / 1000000)',
      'u("resolution") == "480p" && u("video_input") == "video" ? tier("480p·video", u("tokens") * 3 / 1000000)',
      'u("resolution") == "720p" && u("video_input") == "none" ? tier("720p·none", u("tokens") * 4 / 1000000)',
      'u("resolution") == "720p" && u("video_input") == "video" ? tier("720p·video", u("tokens") * 5 / 1000000)',
      'u("resolution") == "1080p" && u("video_input") == "none" ? tier("1080p·none", u("tokens") * 6 / 1000000)',
      'u("resolution") == "1080p" && u("video_input") == "video" ? tier("1080p·video", u("tokens") * 7 / 1000000)',
      'u("resolution") == "4k" && u("video_input") == "none" ? tier("4k·none", u("tokens") * 8 / 1000000)',
      'tier("4k·video", u("tokens") * 9 / 1000000)',
    ].join(' : ')
    const matrix = tryParseTaskMatrixConfig(expression, schema)
    assert.ok(matrix)
    assert.deepEqual(
      matrix.rows.map((row) => [
        row.combination.resolution,
        row.unitPrices.tokens,
      ]),
      [
        ['480p', 2],
        ['720p', 4],
        ['1080p', 6],
      ]
    )
    const generated = generateTaskExprFromConfig(
      { tiers: taskMatrixToTiers(matrix, schema) },
      schema
    )
    for (const resolution of ['480p', '720p', '1080p']) {
      const saved = evaluateBillingExpression(expression, {
        usage: { tokens: 1000000, resolution, video_input: 'none' },
      })
      const resaved = evaluateBillingExpression(generated, {
        usage: { tokens: 1000000, resolution },
      })
      assert.ok(saved.status === 'success' && resaved.status === 'success')
      assert.equal(resaved.cost, saved.cost)
    }
  })

  test('skips tiers on enum values the schema no longer declares and keeps the reachable prices', () => {
    // Seedance 2.0 mini now declares 480p/720p only; the saved expression still prices 1080p and 4k.
    const miniSchema: BillingUsageSchema = {
      tokens: { type: 'number', unit: 'token' },
      resolution: { enum: ['480p', '720p'] },
      video_input: { enum: ['none', 'video'] },
    }
    const matrix = tryParseTaskMatrixConfig(
      'u("resolution") == "4k" && u("video_input") == "video" ? tier("4k_video", u("tokens") * 16 / 1000000) : u("resolution") == "4k" ? tier("4k", u("tokens") * 26 / 1000000) : u("resolution") == "1080p" && u("video_input") == "video" ? tier("1080p_video", u("tokens") * 31 / 1000000) : u("resolution") == "1080p" ? tier("1080p", u("tokens") * 51 / 1000000) : u("video_input") == "video" ? tier("video", u("tokens") * 28 / 1000000) : tier("base", u("tokens") * 46 / 1000000)',
      miniSchema
    )
    assert.ok(matrix)
    assert.deepEqual(
      matrix.rows.map((row) => [
        row.combination.resolution,
        row.combination.video_input,
        row.unitPrices.tokens,
      ]),
      [
        ['480p', 'none', 46],
        ['480p', 'video', 28],
        ['720p', 'none', 46],
        ['720p', 'video', 28],
      ]
    )
    const onlyRetired = tryParseTaskMatrixConfig(
      'u("mode") == "ultra" ? tier("ultra", u("seconds") * 0.8) : tier("base", u("seconds") * 0.4)',
      singleEnumSchema
    )
    assert.deepEqual(
      onlyRetired?.rows.map((row) => row.unitPrices.seconds),
      [0.4, 0.4]
    )
  })

  test('expands a tier condition that omits an enum field', () => {
    const schema: BillingUsageSchema = {
      seconds: { type: 'number', unit: 'second' },
      mode: { enum: ['std', 'pro'] },
      quality: { enum: ['high'] },
    }
    const expression =
      'u("mode") == "std" ? tier("std", u("seconds") * 0.4) : tier("pro", u("seconds") * 0.8)'

    assert.deepEqual(
      tryParseTaskMatrixConfig(expression, schema)?.rows.map(
        (row) => row.unitPrices
      ),
      [{ seconds: 0.4 }, { seconds: 0.8 }]
    )
  })

  test('rejects duplicate conditions for one enum field in a tier', () => {
    const schema: BillingUsageSchema = {
      seconds: { type: 'number', unit: 'second' },
      mode: { enum: ['std', 'pro'] },
      quality: { enum: ['high'] },
    }
    const expression =
      'u("mode") == "std" && u("mode") == "pro" ? tier("std", u("seconds") * 0.4) : tier("pro", u("seconds") * 0.8)'

    assert.equal(tryParseTaskMatrixConfig(expression, schema), null)
  })

  test('preserves first-match precedence for duplicate combinations', () => {
    const schema: BillingUsageSchema = {
      seconds: { type: 'number', unit: 'second' },
      mode: { enum: ['std', 'pro', 'ultra'] },
    }
    const expression =
      'u("mode") == "std" ? tier("one", u("seconds") * 0.4) : u("mode") == "std" ? tier("two", u("seconds") * 0.6) : tier("base", u("seconds") * 0.8)'

    assert.deepEqual(
      tryParseTaskMatrixConfig(expression, schema)?.rows.map(
        (row) => row.unitPrices
      ),
      [{ seconds: 0.4 }, { seconds: 0.8 }, { seconds: 0.8 }]
    )
  })

  test('expands fallbacks over multiple combinations and permits unused fallbacks', () => {
    const threeValueSchema: BillingUsageSchema = {
      seconds: { type: 'number', unit: 'second' },
      mode: { enum: ['std', 'pro', 'ultra'] },
    }
    const partialExpression =
      'u("mode") == "std" ? tier("std", u("seconds") * 0.4) : tier("base", u("seconds") * 0.8)'
    const excessExpression =
      'u("mode") == "std" ? tier("std", u("seconds") * 0.4) : u("mode") == "pro" ? tier("pro", u("seconds") * 0.6) : tier("extra", u("seconds") * 0.8)'

    assert.deepEqual(
      tryParseTaskMatrixConfig(partialExpression, threeValueSchema)?.rows.map(
        (row) => row.unitPrices
      ),
      [{ seconds: 0.4 }, { seconds: 0.8 }, { seconds: 0.8 }]
    )
    assert.deepEqual(
      tryParseTaskMatrixConfig(excessExpression, singleEnumSchema)?.rows.map(
        (row) => row.unitPrices
      ),
      [{ seconds: 0.4 }, { seconds: 0.6 }]
    )
  })

  test('rejects a conditional expression without an unconditioned final tier', () => {
    const expression = 'u("mode") == "std" ? tier("std", u("seconds") * 0.4)'

    assert.equal(tryParseTaskMatrixConfig(expression, singleEnumSchema), null)
  })

  test('keeps the first tier when the profile drops every enum field', () => {
    const expression =
      'u("mode") == "std" ? tier("std", u("seconds") * 0.4) : tier("base", u("seconds") * 0.8)'

    assert.deepEqual(
      tryParseTaskMatrixConfig(expression, numberOnlySchema)?.rows.map(
        (row) => row.unitPrices
      ),
      [{ seconds: 0.4 }]
    )
  })
})
