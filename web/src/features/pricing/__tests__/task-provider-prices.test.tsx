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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { DynamicPricingBreakdown } from '../components/dynamic-pricing-breakdown'
import { ModelCard } from '../components/model-card'
import { ModelDetailsContent } from '../components/model-details'
import { ModelPriceCell } from '../components/model-price-cell'
import { getTaskPricingDisplayTiers } from '../lib/task-matrix-display'
import { taskEnumLabel, taskPricingConditions } from '../lib/task-price-display'
import type { PricingModel, BillingUsageSchema } from '../types'
import { model, clients } from './task-price-display-fixture'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

const videoSchema: BillingUsageSchema = {
  tokens: {
    type: 'number',
    unit: 'token',
    description: { en: 'Billing token unit price', zh: '计费 Token 单价' },
  },
  resolution: {
    enum: ['480p', '720p', '1080p'],
    description: { en: 'Output resolution', zh: '输出分辨率' },
  },
  video_input: {
    enum: ['none', 'video'],
    description: { en: 'Reference video input', zh: '参考视频输入' },
    enumLabels: {
      none: { en: 'No reference video', zh: '无参考视频' },
      video: { en: 'With reference video', zh: '有参考视频' },
    },
  },
}
const videoExpression =
  'u("video_input") == "none" ? tier("none", u("tokens") * 10 / 1000000) : tier("video", u("tokens") * 6 / 1000000)'

it('uses plugin option labels and infers a unique fallback without expanding unrelated fields', async () => {
  render(
    <DynamicPricingBreakdown
      billingExpr={videoExpression}
      usageSchema={videoSchema}
    />
  )
  expect(screen.getAllByText('No reference video')).toHaveLength(2)
  expect(screen.getAllByText('With reference video')).toHaveLength(2)
  expect(screen.queryByText('Other cases')).not.toBeInTheDocument()
  expect(screen.queryByText('Pricing conditions')).not.toBeInTheDocument()
  expect(screen.queryByText('480p')).not.toBeInTheDocument()
  await act(() => i18next.changeLanguage('zhCN'))
  expect(screen.getAllByText('无参考视频')).toHaveLength(2)
  expect(screen.getAllByText('有参考视频')).toHaveLength(2)
  await act(() => i18next.changeLanguage('ja'))
  expect(screen.getAllByText('With reference video')).toHaveLength(2)
})

it('names ambiguous fallback rows other cases and keeps unmatched enum values readable', () => {
  const schema = {
    ...videoSchema,
    video_input: {
      ...videoSchema.video_input,
      enum: ['none', 'video', 'mixed'],
    },
  }
  render(
    <DynamicPricingBreakdown
      billingExpr={videoExpression}
      usageSchema={schema}
    />
  )
  expect(screen.getAllByText('Other cases')).toHaveLength(2)
  expect(taskEnumLabel(schema.video_input, 'mixed', 'zhCN')).toBe('mixed')
  expect(
    taskPricingConditions(
      [{ field: 'video_input', value: 'mixed' }],
      schema,
      'en',
      (key) => key
    )
  ).toBe('Reference video input: mixed')
  expect(
    taskEnumLabel(
      { enum: ['x'], enumLabels: { x: { en: 'English', zh: '中文' } } },
      'x',
      'fr'
    )
  ).toBe('English')
})

it('preserves all conditions and leaves multiple possible fallback combinations unspecified', () => {
  const tiers = getTaskPricingDisplayTiers(
    'u("resolution") == "720p" && u("video_input") == "none" ? tier("one", u("tokens") * 10 / 1000000) : tier("rest", u("tokens") * 6 / 1000000)',
    videoSchema
  )
  expect(
    taskPricingConditions(tiers[0].conditions, videoSchema, 'en', (key) => key)
  ).toBe('Output resolution: 720p · No reference video')
  expect(tiers[1].conditions).toEqual([])
})

it('uses the same recharge conversion and token unit in task condition prices', () => {
  render(
    <DynamicPricingBreakdown
      billingExpr={videoExpression}
      usageSchema={videoSchema}
      taskPriceOptions={{
        showRechargePrice: true,
        priceRate: 1,
        usdExchangeRate: 2,
      }}
    />
  )
  expect(screen.getAllByText('$5/1M token')).toHaveLength(2)
  expect(screen.getAllByText('$3/1M token')).toHaveLength(2)
})

it('switches provider group prices, localized conditions and examples, and shows unconfigured providers', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { data: { groups: [] } } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const shared: PricingModel = {
    ...model,
    quota_type: 1,
    model_price: 0.25,
    billing_plugin_variants: [
      {
        plugin_key: 'alpha',
        plugin_name: 'Alpha',
        billing_expr: 'tier("alpha", u("seconds") * 0.4)',
        billing_usage_schema: {
          seconds: {
            type: 'number',
            unit: 'second',
            description: 'Video unit price',
          },
        },
        billing_usage_examples: [
          { label: 'Alpha sample', facts: { seconds: 5 } },
        ],
      },
      {
        plugin_key: 'beta',
        plugin_name: 'Beta',
        billing_expr:
          'u("mode") == "pro" ? tier("pro", u("credits") * 3) : tier("base", u("credits") * 1.5)',
        billing_usage_schema: {
          credits: {
            type: 'number',
            unit: 'credit',
            description: 'Credit unit price',
          },
          mode: {
            enum: ['base', 'pro'],
            enumLabels: {
              base: { en: 'Standard mode', zh: '标准模式' },
              pro: { en: 'Professional mode', zh: '专业模式' },
            },
          },
        },
        billing_usage_examples: [
          { label: 'Beta sample', facts: { credits: 2, mode: 'base' } },
        ],
      },
      {
        plugin_key: 'gamma',
        plugin_name: 'Gamma',
        billing_expr: '',
        billing_usage_schema: { images: { type: 'number', unit: 'count' } },
      },
      {
        plugin_key: 'delta',
        plugin_name: 'Delta',
        billing_mode: 'ratio',
        billing_expr: '',
        billing_usage_schema: { images: { type: 'number', unit: 'count' } },
      },
    ],
  }
  render(
    <QueryClientProvider client={client}>
      <ModelDetailsContent
        model={shared}
        groupRatio={{ default: 2 }}
        usableGroup={{ default: { desc: '', ratio: 2 } }}
        endpointMap={{}}
        autoGroups={[]}
        priceRate={1}
        usdExchangeRate={1}
        tokenUnit='M'
      />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  const alpha = screen.getByRole('tab', { name: 'Alpha' })
  expect(alpha).toHaveAttribute('aria-selected', 'true')
  let panel = screen.getByRole('tabpanel', { name: 'Alpha' })
  expect(within(panel).getByText('Alpha sample')).toBeVisible()
  expect(within(panel).getByText('$0.8')).toBeVisible()
  await user.click(alpha)
  await user.keyboard('{ArrowRight}')
  expect(screen.getByRole('tab', { name: 'Beta' })).toHaveFocus()
  await user.keyboard('{Enter}')
  expect(screen.getByRole('tab', { name: 'Beta' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  panel = screen.getByRole('tabpanel', { name: 'Beta' })
  expect(within(panel).getByText('Beta sample')).toBeVisible()
  expect(within(panel).queryByText('Alpha sample')).not.toBeInTheDocument()
  expect(within(panel).getByText('Professional mode')).toBeVisible()
  expect(within(panel).getByText('$3')).toBeVisible()
  expect(within(panel).getByText('$6')).toBeVisible()
  await act(() => i18next.changeLanguage('zhCN'))
  expect(within(panel).getByText('专业模式')).toBeVisible()
  await act(() => i18next.changeLanguage('en'))
  await user.click(screen.getByRole('tab', { name: 'Gamma' }))
  panel = screen.getByRole('tabpanel', { name: 'Gamma' })
  expect(
    within(panel).getByText(
      'This model is billed by usage, but the administrator has not configured its pricing yet.'
    )
  ).toBeVisible()
  expect(within(panel).queryByRole('table')).not.toBeInTheDocument()
  await user.click(screen.getByRole('tab', { name: 'Delta' }))
  panel = screen.getByRole('tabpanel', { name: 'Delta' })
  expect(within(panel).getByText('$0.5')).toBeVisible()
})

it('shows provider count, price range and missing-price status in both list and card views', () => {
  const shared: PricingModel = {
    ...model,
    billing_mode: undefined,
    billing_expr: undefined,
    billing_plugin_variants: [
      {
        plugin_key: 'alpha',
        plugin_name: 'Alpha',
        billing_expr: 'tier("alpha", u("seconds") * 0.4)',
        billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
      },
      {
        plugin_key: 'beta',
        plugin_name: 'Beta',
        billing_expr: 'tier("beta", u("seconds") * 0.8)',
        billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
      },
      {
        plugin_key: 'gamma',
        plugin_name: 'Gamma',
        billing_expr: '',
        billing_usage_schema: { credits: { type: 'number', unit: 'credit' } },
      },
    ],
  }
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ModelPriceCell model={shared} />
      <ModelCard model={shared} onClick={vi.fn()} />
    </QueryClientProvider>
  )
  expect(screen.getAllByText(/3 providers/)).toHaveLength(2)
  expect(screen.getAllByText(/Not configured for some providers/)).toHaveLength(
    2
  )
  expect(screen.getByText('0.4 – 0.8/s')).toBeVisible()
  expect(screen.getByText('$0.4 – $0.8')).toBeVisible()
})
