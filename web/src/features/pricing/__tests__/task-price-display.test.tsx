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
import { act, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { DynamicPricingBreakdown } from '../components/dynamic-pricing-breakdown'
import { ModelCard } from '../components/model-card'
import { ModelDetailsContent } from '../components/model-details'
import { ModelPriceCell } from '../components/model-price-cell'
import {
  hasSimpleTaskPricing,
  taskPriceLabel,
  taskUsageUnitLabel,
} from '../lib/task-price-display'
import type { PricingModel } from '../types'
import { model, clients } from './task-price-display-fixture'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

it('shows an explicit free request price alongside token prices with distinct units', () => {
  render(
    <DynamicPricingBreakdown
      billingExpr='len < 1000 ? tier("free", fixed(0)) : tier("tokens", p * 2 + c * 8)'
      matchedTierLabel='free'
    />
  )
  expect(screen.getAllByText('$0/request').length).toBeGreaterThan(0)
  expect(screen.getAllByText('Input / 1M token').length).toBeGreaterThan(0)
  expect(screen.getAllByText('Price per request').length).toBeGreaterThan(0)
})

it('renders weekday and hour conditions as time windows instead of expression source', () => {
  const condition =
    'weekday("Asia/Shanghai") >= 1 && weekday("Asia/Shanghai") <= 5 && ((hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 12) || (hour("Asia/Shanghai") >= 14 && hour("Asia/Shanghai") < 18))'
  render(
    <DynamicPricingBreakdown
      billingExpr={`${condition} ? tier("peak", p * 3 + c * 9 + cr * 0.1) : tier("off_peak", p * 1.5 + c * 4.5 + cr * 0.05)`}
    />
  )
  expect(
    screen.getAllByText('Mon–Fri 09:00–12:00 or 14:00–18:00 (Asia/Shanghai)')
      .length
  ).toBeGreaterThan(0)
  expect(
    screen.getAllByText(
      'Outside these times: Mon–Fri 09:00–12:00 or 14:00–18:00 (Asia/Shanghai)'
    ).length
  ).toBeGreaterThan(0)
  expect(screen.queryByText(/weekday\(/)).not.toBeInTheDocument()
})

it('shows nested task conditions and prices in detail and group tables without ambiguous log matches', () => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { data: { groups: [] } } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const nestedModel: PricingModel = {
    ...model,
    billing_expr:
      'tier("standard", u("seconds") * (hour("Asia/Shanghai") >= 18 && hour("Asia/Shanghai") < 22 ? (u("resolution") == "4K" ? 0.12 : 0.072) : (u("resolution") == "4K" ? 0.15 : 0.09)))',
    billing_usage_schema: {
      seconds: { type: 'number', unit: 'second' },
      resolution: { enum: ['768P', '4K'] },
    },
  }
  render(
    <QueryClientProvider client={client}>
      <ModelCard model={nestedModel} onClick={vi.fn()} />
      <ModelPriceCell model={nestedModel} />
      <ModelDetailsContent
        model={nestedModel}
        groupRatio={{ default: 2 }}
        usableGroup={{ default: { desc: '', ratio: 2 } }}
        endpointMap={{}}
        autoGroups={[]}
        priceRate={1}
        usdExchangeRate={1}
        tokenUnit='M'
      />
      <DynamicPricingBreakdown
        billingExpr={nestedModel.billing_expr}
        usageSchema={nestedModel.billing_usage_schema}
        matchedTierLabel='standard'
        usageFacts={{ seconds: 10, resolution: '4K' }}
      />
    </QueryClientProvider>
  )
  expect(
    screen.queryByText('Special billing expression')
  ).not.toBeInTheDocument()
  expect(
    screen.getAllByText(/resolution: 4K · 18:00–22:00 \(Asia\/Shanghai\)/)
      .length
  ).toBeGreaterThan(0)
  expect(
    screen.getAllByText(/resolution: 768P · Outside these times:/).length
  ).toBeGreaterThan(0)
  expect(screen.getByText('$0.072 – $0.15')).toBeVisible()
  expect(screen.getAllByText('$0.24').length).toBeGreaterThan(0)
  expect(screen.queryByText('Matched')).not.toBeInTheDocument()
})

it('explains missing task metadata while retaining the original expression', () => {
  const expression = 'tier("base", u("seconds") * 0.09)'
  render(<DynamicPricingBreakdown billingExpr={expression} />)
  expect(
    screen.getByText(
      'Task usage metadata is unavailable. Pricing details cannot be displayed.'
    )
  ).toBeVisible()
  expect(screen.getByText(expression)).toBeVisible()
})

it('falls back for omitted count labels and preserves canonical units for other quantities', () => {
  expect(taskUsageUnitLabel({ unit: 'count' }, 'zhCN', '次')).toBe('次')
  expect(
    taskUsageUnitLabel(
      { unit: 'token', unitLabel: { en: 'image' } },
      'en',
      '1M token'
    )
  ).toBe('1M token')
})

const imageModel: PricingModel = {
  ...model,
  model_name: 'image-model',
  billing_expr: 'tier("images", u("image_count") * 0.2)',
  billing_usage_schema: {
    image_count: {
      type: 'number',
      unit: 'count',
      unitLabel: { en: 'image', zh: '张', 'zh-TW': '張' },
      description: { en: 'Image generation unit price', zh: '图片生成单价' },
    },
  },
}

it.each([false, true])(
  'shows localized image labels and units in base and group pricing when configured=%s',
  async (configured) => {
    vi.spyOn(api, 'get').mockResolvedValue({ data: { data: { groups: [] } } })
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    clients.push(client)
    render(
      <QueryClientProvider client={client}>
        <ModelDetailsContent
          model={{
            ...imageModel,
            billing_expr: configured ? imageModel.billing_expr : undefined,
          }}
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
    await act(() => i18next.changeLanguage('zhCN'))
    expect(screen.getAllByText('图片生成单价')).toHaveLength(2)
    expect(screen.getAllByText(configured ? '/ 张' : '张')).toHaveLength(2)
    expect(screen.queryByText('image_count')).not.toBeInTheDocument()
    if (configured) {
      expect(screen.getByText('$0.2')).toBeVisible()
      expect(screen.getByText('$0.4')).toBeVisible()
    }
  }
)

it('updates count unit labels across cards, table cells and breakdowns with locale fallback', async () => {
  render(
    <>
      <div data-testid='card'>
        <ModelCard model={imageModel} onClick={() => {}} />
      </div>
      <div data-testid='cell'>
        <ModelPriceCell model={imageModel} />
      </div>
      <div data-testid='breakdown'>
        <DynamicPricingBreakdown
          billingExpr={imageModel.billing_expr}
          usageSchema={imageModel.billing_usage_schema}
        />
      </div>
    </>
  )
  for (const [language, unit] of [
    ['en', 'image'],
    ['zhTW', '張'],
    ['zhCN', '张'],
    ['fr', 'image'],
  ]) {
    await act(() => i18next.changeLanguage(language))
    for (const surface of ['card', 'cell', 'breakdown']) {
      expect(screen.getByTestId(surface)).toHaveTextContent(
        new RegExp(`/\\s*${unit}`)
      )
    }
  }
})

it('refreshes memoized provider prices when the group or display currency changes', () => {
  const previous = useSystemConfigStore.getState().config.currency
  useSystemConfigStore
    .getState()
    .setConfig({ currency: DEFAULT_CURRENCY_CONFIG })
  try {
    const shared = {
      ...model,
      enable_groups: ['default', 'premium'],
      group_ratio: { default: 1, premium: 3 },
      billing_plugin_variants: [
        {
          plugin_key: 'alpha',
          plugin_name: 'Alpha',
          billing_expr: model.billing_expr ?? '',
          billing_usage_schema: model.billing_usage_schema ?? {},
        },
      ],
    }
    const view = render(
      <ModelPriceCell model={shared} options={{ selectedGroup: 'default' }} />
    )
    expect(view.container).toHaveTextContent('0.22/unit')
    view.rerender(
      <ModelPriceCell model={shared} options={{ selectedGroup: 'premium' }} />
    )
    expect(view.container).toHaveTextContent('0.66/unit')
    act(() =>
      useSystemConfigStore.getState().setConfig({
        currency: {
          ...DEFAULT_CURRENCY_CONFIG,
          quotaDisplayType: 'CNY',
          usdExchangeRate: 2,
        },
      })
    )
    expect(view.container).toHaveTextContent('1.32/unit')
  } finally {
    act(() => useSystemConfigStore.getState().setConfig({ currency: previous }))
  }
})

it('shows one standard task price and a localized group price without duplicate tiers', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { data: { groups: [] } } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ModelDetailsContent
        model={model}
        groupRatio={{ default: 2 }}
        usableGroup={{ default: { desc: '', ratio: 2 } }}
        endpointMap={{}}
        autoGroups={[]}
        priceRate={1}
        usdExchangeRate={7}
        tokenUnit='M'
      />
    </QueryClientProvider>
  )
  expect(
    screen.getAllByText('Song generation unit price', { exact: false })
  ).toHaveLength(2)
  expect(screen.queryByText('Tiered price table')).not.toBeInTheDocument()
  expect(screen.queryByText('Dynamic Pricing')).not.toBeInTheDocument()
  expect(screen.queryByText('music')).not.toBeInTheDocument()
  expect(screen.getByText('$0.22')).toBeVisible()
  expect(screen.getByText('$0.44')).toBeVisible()
  await act(() => i18next.changeLanguage('zhCN'))
  expect(screen.getAllByText('生成歌曲单价', { exact: false })).toHaveLength(2)
  await act(() => i18next.changeLanguage('fr'))
  expect(
    screen.getAllByText('Song generation unit price', { exact: false })
  ).toHaveLength(2)
})

it('labels even a single task price on model cards', async () => {
  render(<ModelCard model={model} onClick={() => {}} />)
  expect(screen.getByText('Song generation unit price')).toBeVisible()
  await act(() => i18next.changeLanguage('zhCN'))
  expect(screen.getByText('生成歌曲单价')).toBeVisible()
})

it('preserves condition tables, boolean states and additional charges', () => {
  render(
    <DynamicPricingBreakdown
      billingExpr='u("audio") == true ? tier("audio", 1 + u("seconds") * 0.8) : tier("silent", u("seconds") * 0.4)'
      usageSchema={{
        seconds: {
          type: 'number',
          unit: 'second',
          description: { en: 'Video generation unit price' },
        },
        audio: {
          type: 'boolean',
          description: { en: 'Whether audio is generated' },
        },
      }}
    />
  )
  expect(
    screen.getByRole('columnheader', { name: 'Applicable conditions' })
  ).toBeVisible()
  expect(screen.queryByText('Pricing conditions')).not.toBeInTheDocument()
  expect(
    screen.getAllByText('Whether audio is generated: Yes').length
  ).toBeGreaterThan(0)
  expect(
    screen.getAllByText('Whether audio is generated: No').length
  ).toBeGreaterThan(0)
  expect(screen.getAllByText('Additional charge').length).toBeGreaterThan(0)
  expect(screen.getAllByText('Video generation unit price')[0]).toHaveClass(
    'whitespace-normal',
    'break-words'
  )
})

it('keeps rules and custom expressions out of the simple price layout', () => {
  expect(hasSimpleTaskPricing(model)).toBe(true)
  expect(
    hasSimpleTaskPricing({
      ...model,
      billing_expr: `${model.billing_expr}|||when(header("x-fast") == "true") * 2`,
    })
  ).toBe(false)
  expect(
    hasSimpleTaskPricing({
      ...model,
      billing_expr: 'max(u("clips"), 2) * 0.22',
    })
  ).toBe(false)
  expect(taskPriceLabel(undefined, 'clips', 'fr')).toBe('clips')
  expect(
    taskPriceLabel({ en: 'Song price', zh: '歌曲单价' }, 'clips', 'zh-TW')
  ).toBe('歌曲单价')
  expect(
    taskPriceLabel({ en: 'Song price', zh: '歌曲单价' }, 'clips', 'ja')
  ).toBe('Song price')
})
