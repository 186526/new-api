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
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import { evaluateBillingExpression } from '@/features/pricing/lib/billing-expression/runtime'
import { api } from '@/lib/api'

import { previewModelPricing } from '../api'
import { renderEditor, selectCurrency, commit } from './editor-currency-fixture'

it('reads preview prices and billing metadata from the common data envelope', async () => {
  const effective = { ModelRatio: 0, CompletionRatio: 2 }
  const billingDetails = { audio_input_price: 1 }
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        effective,
        cache_write_mode: 'none',
        billing_details: billingDetails,
      },
    },
  })
  await expect(
    previewModelPricing({ model_name: 'gemini-2.5-flash', pricing: effective })
  ).resolves.toEqual({ effective, cacheWriteMode: 'none', billingDetails })
})

it('previews legacy conversion in the selected currency and applies only after confirmation', async () => {
  const expression = 'tier("base", p * 2 + c * 4 + cr * 0)'
  const effective = {
    ModelRatio: 1,
    CompletionRatio: 2,
    CacheRatio: 0,
    CreateCacheRatio: 1.25,
    ImageRatio: 1,
  }
  const preview = vi.spyOn(api, 'post').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('/convert')
        ? { expression, effective, cache_write_mode: 'none' }
        : { effective, cache_write_mode: 'none' },
    },
  }))
  const save = vi.spyOn(api, 'patch')
  const editor = renderEditor({ cacheRatio: '0' })
  await selectCurrency('Site currency (CNY)')
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Convert to expression' }))
  let dialog = await screen.findByRole('alertdialog', {
    name: 'Preview pricing conversion',
  })
  const before = within(dialog).getByRole('region', {
    name: 'Before conversion',
  })
  const after = within(dialog).getByRole('region', {
    name: 'After conversion',
  })
  expect(within(before).getAllByText(/¥14/).length).toBeGreaterThan(0)
  expect(within(after).getAllByText(/¥14/).length).toBeGreaterThan(0)
  expect(within(before).getByText(/^¥0 /)).toBeVisible()
  expect(within(after).getByText(/^¥0 /)).toBeVisible()
  expect(within(after).getByText(expression)).toBeVisible()
  expect(
    within(before).queryByText('Image input price')
  ).not.toBeInTheDocument()
  expect(within(after).queryByText('Image input price')).not.toBeInTheDocument()
  expect(within(dialog).queryByRole('combobox')).not.toBeInTheDocument()
  expect(
    within(before).queryByText('Cache write price')
  ).not.toBeInTheDocument()
  expect(
    within(after).queryByText('Cache create price')
  ).not.toBeInTheDocument()
  expect(
    within(dialog).queryByText('Cache create (1h) price')
  ).not.toBeInTheDocument()
  const original = await commit(editor.ref)
  expect(original).toMatchObject({
    billingMode: 'per-token',
    ratio: '1',
    cacheRatio: '0',
  })
  expect(editor.dirty).toHaveBeenLastCalledWith(false)
  await userEvent
    .setup()
    .click(within(dialog).getByRole('button', { name: 'Cancel' }))
  expect(await commit(editor.ref)).toEqual(original)
  expect(save).not.toHaveBeenCalled()
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Convert to expression' }))
  dialog = await screen.findByRole('alertdialog', {
    name: 'Preview pricing conversion',
  })
  await userEvent
    .setup()
    .click(within(dialog).getByRole('button', { name: 'Apply to draft' }))
  await waitFor(() =>
    expect(screen.getByRole('tab', { name: 'Expression' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
  )
  expect(preview).toHaveBeenCalledWith('/api/option/model_pricing/convert', {
    model_name: 'currency-model',
    pricing: {
      'billing_setting.billing_mode': 'ratio',
      ModelRatio: 1,
      CompletionRatio: 2,
      CacheRatio: 0,
    },
  })
  expect(save).not.toHaveBeenCalled()
  expect(await commit(editor.ref)).toMatchObject({
    billingMode: 'tiered_expr',
    billingExpr: expression,
    ratio: '1',
    cacheRatio: '0',
  })
  await userEvent
    .setup()
    .click(screen.getByRole('tab', { name: 'Per-token (deprecated)' }))
  expect(
    screen.getByRole('button', { name: 'Convert to expression' })
  ).toBeDisabled()
})

it.each([
  {
    name: 'custom-cache',
    ratio: 0,
    mode: 'standard',
    expression: 'tier("base", p * 2 + c * 4 + cr * 1 + cc * 0)',
  },
  {
    name: 'custom-claude',
    ratio: 1.5,
    mode: 'claude_ttl',
    expression: 'tier("base", p * 2 + c * 4 + cr * 1 + cc * 3 + cc1h * 4.8)',
  },
  {
    name: 'custom-gpt',
    ratio: 1.5,
    mode: 'openai_ttl',
    expression: 'tier("base", p * 2 + c * 4 + cr * 1 + cc * 3 + cc12h * 6)',
  },
])(
  'keeps configured cache prices visible on both sides for $name',
  async (fixture) => {
    const effective = {
      ModelRatio: 1,
      CompletionRatio: 2,
      CacheRatio: 0.5,
      CreateCacheRatio: fixture.ratio,
      ImageRatio: 1,
    }
    vi.spyOn(api, 'post').mockImplementation(async (url) => ({
      data: {
        success: true,
        data: url.endsWith('/convert')
          ? {
              effective,
              expression: fixture.expression,
              cache_write_mode: fixture.mode,
            }
          : { effective, cache_write_mode: fixture.mode },
      },
    }))
    const editor = renderEditor({
      name: fixture.name,
      createCacheRatio: String(fixture.ratio),
    })
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Convert to expression' }))
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Preview pricing conversion',
    })
    for (const side of ['Before conversion', 'After conversion']) {
      const panel = within(dialog).getByRole('region', { name: side })
      let label =
        side === 'Before conversion'
          ? 'Cache write price'
          : 'Cache create price'
      if (fixture.mode === 'claude_ttl') label = 'Cache Creation (5m)'
      if (fixture.mode === 'openai_ttl') label = 'Cache Creation (30m)'
      expect(
        within(panel).getByText(label).nextElementSibling
      ).toHaveTextContent(`$${fixture.ratio * 2} / 1M token`)
      if (fixture.mode === 'claude_ttl') {
        expect(
          within(panel).getByText('Cache create (1h) price').nextElementSibling
        ).toHaveTextContent('$4.8 / 1M token')
      } else {
        expect(
          within(panel).queryByText('Cache create (1h) price')
        ).not.toBeInTheDocument()
      }
      if (fixture.mode === 'openai_ttl') {
        expect(
          within(panel).getByText('Cache create (12h) price').nextElementSibling
        ).toHaveTextContent('$6 / 1M token')
      } else {
        expect(
          within(panel).queryByText('Cache create (12h) price')
        ).not.toBeInTheDocument()
      }
    }
    await userEvent
      .setup()
      .click(within(dialog).getByRole('button', { name: 'Apply to draft' }))
    expect(await commit(editor.ref)).toMatchObject({
      billingExpr: fixture.expression,
      createCacheRatio: String(fixture.ratio),
    })
  }
)

it.each([
  {
    name: 'gpt-4-32k',
    inputRatio: 30,
    cacheRatio: 1,
    expression: 'tier("base", p * 60 + c * 120)',
  },
  {
    name: 'free-cache-model',
    inputRatio: 0,
    cacheRatio: 0,
    expression: 'tier("base", p * 0 + c * 0 + cr * 0)',
  },
  {
    name: 'overlapping-cache',
    inputRatio: 30,
    cacheRatio: 1,
    createCacheRatio: 1.25,
    expression: 'tier("base", p * 60 + c * 120 + cr * 60 + cc * 75)',
  },
])(
  'merges equal cache prices while preserving explicit free cache for $name',
  async (fixture) => {
    const effective = {
      ModelRatio: fixture.inputRatio,
      CompletionRatio: 2,
      CacheRatio: fixture.cacheRatio,
      CreateCacheRatio: 1.25,
      ImageRatio: 1,
    }
    vi.spyOn(api, 'post').mockImplementation(async (url) => ({
      data: {
        success: true,
        data: url.endsWith('/convert')
          ? {
              effective,
              expression: fixture.expression,
              cache_write_mode:
                fixture.createCacheRatio === undefined ? 'none' : 'standard',
            }
          : {
              effective,
              cache_write_mode:
                fixture.createCacheRatio === undefined ? 'none' : 'standard',
            },
      },
    }))
    const editor = renderEditor({
      name: fixture.name,
      ratio: String(fixture.inputRatio),
      cacheRatio: String(fixture.cacheRatio),
      createCacheRatio: fixture.createCacheRatio?.toString(),
    })
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Convert to expression' }))
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Preview pricing conversion',
    })
    for (const side of ['Before conversion', 'After conversion']) {
      const panel = within(dialog).getByRole('region', { name: side })
      if (fixture.cacheRatio === 1) {
        expect(
          within(panel).queryByText('Cache read price')
        ).not.toBeInTheDocument()
      } else {
        expect(
          within(panel).getByText('Cache read price').nextElementSibling
        ).toHaveTextContent('$0 / 1M token')
      }
      expect(
        within(panel).getByText('Input price').nextElementSibling
      ).toHaveTextContent(`$${fixture.inputRatio * 2} / 1M token`)
    }
    await userEvent
      .setup()
      .click(within(dialog).getByRole('button', { name: 'Apply to draft' }))
    expect(await commit(editor.ref)).toMatchObject({
      billingExpr: fixture.expression,
      cacheRatio: String(fixture.cacheRatio),
    })
  }
)

it('discards a conversion preview when the model being edited changes', async () => {
  const effective = { ModelPrice: 0 }
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: { expression: 'tier("request", fixed(0))', effective },
    },
  })
  const editor = renderEditor({ billingMode: 'per-request', price: '0' })
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Convert to expression' }))
  const dialog = await screen.findByRole('alertdialog', {
    name: 'Preview pricing conversion',
  })
  expect(within(dialog).getAllByText(/^\$0 \/ request$/)).toHaveLength(2)
  editor.reload({ name: 'another-model', ratio: '3' })
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(await commit(editor.ref)).toMatchObject({
    name: 'another-model',
    billingMode: 'per-token',
    ratio: '3',
  })
  expect((await commit(editor.ref))?.billingExpr).toBeUndefined()
})

it('previews and retains image quantity and nested quality rules when applying a conversion', async () => {
  const condition =
    'param("quality") == "hd" && (param("size") == "1024x1792" || param("size") == "1792x1024")'
  const expression = `tier("image", fixed(0.04)) * image_count * (${condition} ? 3 : 1)`
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        expression,
        effective: { ModelPrice: 0.04 },
        billing_details: {
          image_count: true,
          request_rules: [{ condition, multiplier: 3 }],
        },
      },
    },
  })
  const editor = renderEditor({
    name: 'dall-e-3',
    billingMode: 'per-request',
    price: '0.04',
  })
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Convert to expression' }))
  const dialog = await screen.findByRole('alertdialog', {
    name: 'Preview pricing conversion',
  })
  for (const name of ['Before conversion', 'After conversion']) {
    const panel = within(dialog).getByRole('region', { name })
    expect(
      within(panel).getByText('Price per image').nextElementSibling
    ).toHaveTextContent('$0.04 / image')
    expect(
      within(panel).getByText('Image count').nextElementSibling
    ).toHaveTextContent('Reserve requested images; settle returned images.')
    expect(within(panel).getByText('× 3')).toBeInTheDocument()
  }
  expect((await commit(editor.ref))?.billingMode).toBe('per-request')
  await userEvent
    .setup()
    .click(within(dialog).getByRole('button', { name: 'Apply to draft' }))
  const committed = await commit(editor.ref)
  expect(committed?.billingExpr).toContain('image_count')
  expect(
    evaluateBillingExpression(committed?.billingExpr || '', {
      imageCount: 2,
      request: { body: { quality: 'hd', size: '1024x1792' } },
    })
  ).toMatchObject({ status: 'success', cost: 240000 })
})

it('shows Gemini audio pricing when the legacy text price is zero without creating a ratio override', async () => {
  const effective = {
    ModelRatio: 0,
    CompletionRatio: 2,
    CacheRatio: 1,
    ImageRatio: 1,
  }
  const expression = 'tier("base", p * 0 + c * 0 + ai * 1)'
  vi.spyOn(api, 'post').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('/convert')
        ? { expression, effective, billing_details: { audio_input_price: 1 } }
        : { effective, billing_details: { audio_input_price: 1 } },
    },
  }))
  const editor = renderEditor({ name: 'gemini-2.5-flash', ratio: '0' })
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Convert to expression' }))
  const dialog = await screen.findByRole('alertdialog', {
    name: 'Preview pricing conversion',
  })
  for (const name of ['Before conversion', 'After conversion']) {
    const panel = within(dialog).getByRole('region', { name })
    expect(
      within(panel).getByText('Audio input price').nextElementSibling
    ).toHaveTextContent('$1 / 1M token')
  }
  await userEvent
    .setup()
    .click(within(dialog).getByRole('button', { name: 'Apply to draft' }))
  const committed = await commit(editor.ref)
  expect(committed?.billingExpr).toBe(expression)
  expect(committed?.audioRatio).toBe('')
})

it.each([0, 2])(
  'keeps an independent image ratio of %s visible in both conversion panels',
  async (imageRatio) => {
    const effective = {
      ModelRatio: 1,
      CompletionRatio: 2,
      ImageRatio: imageRatio,
    }
    vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: {
          expression: `tier("base", p * 2 + c * 4 + img * ${imageRatio * 2})`,
          effective,
        },
      },
    })
    renderEditor({ imageRatio: String(imageRatio) })
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Convert to expression' }))
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Preview pricing conversion',
    })
    for (const title of ['Before conversion', 'After conversion']) {
      const panel = within(dialog).getByRole('region', { name: title })
      expect(within(panel).getByText('Image input price')).toBeVisible()
      expect(
        within(panel).getByText('Image input price').nextElementSibling
      ).toHaveTextContent(`$${imageRatio * 2} / 1M token`)
    }
  }
)

it('opens expression pricing by default when an existing model has no configured prices', () => {
  const editor = renderEditor({
    ratio: '',
    completionRatio: '',
    billingMode: 'per-token',
  })
  expect(screen.getByRole('tab', { name: 'Expression' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  expect(editor.dirty).toHaveBeenLastCalledWith(false)
})

it('preserves a legacy per-request draft when conversion is unsupported', async () => {
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        unsupported_reason:
          'Image prices with count, size or quality adjustments must be converted manually.',
      },
    },
  })
  const editor = renderEditor({
    name: 'gpt-image-2',
    billingMode: 'per-request',
    price: '0',
  })
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Convert to expression' }))
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Image prices with count, size or quality adjustments must be converted manually.'
  )
  const draft = await commit(editor.ref)
  expect(draft).toMatchObject({ billingMode: 'per-request', price: '0' })
  expect(draft?.billingExpr).toBeUndefined()
})
