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
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { render, screen, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import type { ModelPricingConfig } from '@/features/model-pricing/api'
import { usePricingColumns } from '@/features/pricing/components/pricing-columns'
import type { PricingModel } from '@/features/pricing/types'
import { api } from '@/lib/api'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { channel, renderList } from './model-listing-fixture'

function CatalogPrice(props: { model: PricingModel }) {
  const columns = usePricingColumns({ tokenUnit: 'M' })
  const table = useReactTable({
    data: [props.model],
    columns,
    getCoreRowModel: getCoreRowModel(),
  })
  const cell = table
    .getRowModel()
    .rows[0].getAllCells()
    .find((item) => item.column.id === 'price')
  return (
    <div role='group' aria-label='Catalog price'>
      {cell && flexRender(cell.column.columnDef.cell, cell.getContext())}
    </div>
  )
}

it.each([
  {
    name: 'legacy',
    effective: { ModelRatio: 1.5, CompletionRatio: 5, CacheRatio: 0.1 },
    catalog: { model_ratio: 1.5, completion_ratio: 5 },
    text: 'Input3Output15',
  },
  {
    name: 'single-expression',
    effective: {
      'billing_setting.billing_mode': 'tiered_expr',
      'billing_setting.billing_expr': 'tier("base", p * 3 + c * 15 + cr * 0.3)',
    },
    catalog: {
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("base", p * 3 + c * 15 + cr * 0.3)',
    },
    text: 'Input3Output15',
  },
  {
    name: 'tier-expression',
    effective: {
      'billing_setting.billing_mode': 'tiered_expr',
      'billing_setting.billing_expr':
        'len <= 200000 ? tier("standard", p * 3 + c * 15) : tier("long", p * 6 + c * 22.5)',
    },
    catalog: {
      billing_mode: 'tiered_expr',
      billing_expr:
        'len <= 200000 ? tier("standard", p * 3 + c * 15) : tier("long", p * 6 + c * 22.5)',
    },
    text: 'Input3Output15',
  },
  {
    name: 'free-request',
    effective: { ModelPrice: 0 },
    catalog: { quota_type: 1, model_price: 0 },
    text: 'Per-request0USD/request',
  },
  {
    name: 'free-tokens',
    effective: { ModelRatio: 0, CompletionRatio: 2 },
    catalog: { model_ratio: 0, completion_ratio: 2 },
    text: 'Input0Output0',
  },
  {
    name: 'free-expression',
    effective: {
      'billing_setting.billing_mode': 'tiered_expr',
      'billing_setting.billing_expr': 'tier("free", p * 0 + c * 0)',
    },
    catalog: {
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("free", p * 0 + c * 0)',
    },
    text: 'Input0Output0',
  },
])(
  'shows $name effective pricing like the catalog without requiring a listed model',
  async ({ name, effective, catalog, text }) => {
    const model = { ...channel, model_name: name }
    await renderList([model], {
      pricing: [{ model_name: name, version: 'v1', configured: {}, effective }],
    })
    const button = screen.getByRole('button', {
      name: `View pricing for ${name}`,
    })
    expect(button.textContent?.replaceAll(/\s/g, '')).toContain(text)
    expect(button).not.toHaveTextContent('Unset price')
    expect(button).not.toHaveTextContent('Cache')
    render(
      <CatalogPrice
        model={{
          id: 1,
          model_name: name,
          quota_type: 0,
          model_ratio: 0,
          completion_ratio: 0,
          enable_groups: [],
          ...catalog,
        }}
      />
    )
    expect(button.textContent).toBe(
      screen.getByRole('group', { name: 'Catalog price' }).textContent
    )
  }
)

it('shows task tier ranges in the schema unit and converts site currency only once', async () => {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'CNY',
      usdExchangeRate: 7,
    },
  })
  const expression =
    'u("mode") == "pro" ? tier("pro", u("seconds") * 0.8) : tier("std", u("seconds") * 0.4)'
  const schema = {
    seconds: { type: 'number' as const, unit: 'second' as const },
    mode: { enum: ['std', 'pro'] },
  }
  await renderList([channel], {
    pricing: [
      {
        model_name: channel.model_name,
        version: 'v1',
        configured: {},
        effective: {
          'billing_setting.billing_mode': 'tiered_expr',
          'billing_setting.billing_expr': expression,
        },
        usage_schema: schema,
      },
    ],
  })
  const button = screen.getByRole('button', {
    name: 'View pricing for channel-only',
  })
  expect(button).toHaveTextContent(/2.8.*5.6/)
  expect(button).toHaveTextContent('/s')
  expect(button).toHaveTextContent('CNY')
  expect(button).not.toHaveTextContent('¥')
  expect(button).not.toHaveTextContent('1M tokens')
})

it('opens the effective expression breakdown from the price without creating metadata', async () => {
  const expression =
    '(len <= 200000 ? tier("standard", p * 3 + c * 15 + cr * 0.3) : tier("long", p * 6 + c * 22.5 + cr * 0.6)) * (header("x-priority") == "high" ? 2 : 1)'
  await renderList([channel], {
    pricing: [
      {
        model_name: channel.model_name,
        version: 'v1',
        configured: {},
        effective: {
          'billing_setting.billing_mode': 'tiered_expr',
          'billing_setting.billing_expr': expression,
        },
      },
    ],
  })
  const write = vi.spyOn(api, 'post')
  await userEvent.click(
    screen.getByRole('button', { name: 'View pricing for channel-only' })
  )
  const preview = await screen.findByRole('region', { name: 'Current Billing' })
  expect(preview).toHaveTextContent('standard')
  expect(preview).toHaveTextContent('long')
  expect(preview).toHaveTextContent('0.3')
  expect(preview).toHaveTextContent('0.6')
  expect(preview).toHaveTextContent('x-priority')
  expect(write).not.toHaveBeenCalled()
})

it('shows an unrecognized expression as special and retains its full source in pricing details', async () => {
  const expression = 'tier("custom", max(p * 2 + c * 8, 100))'
  await renderList([channel], {
    pricing: [
      {
        model_name: channel.model_name,
        version: 'v1',
        configured: {},
        effective: {
          'billing_setting.billing_mode': 'tiered_expr',
          'billing_setting.billing_expr': expression,
        },
      },
    ],
  })
  const button = screen.getByRole('button', {
    name: 'View pricing for channel-only',
  })
  expect(button).toHaveTextContent('Special billing expression')
  expect(button).not.toHaveTextContent('$2')
  expect(button).not.toHaveTextContent(expression)
  await userEvent.click(button)
  const preview = await screen.findByRole('region', { name: 'Current Billing' })
  expect(preview).toHaveTextContent(expression)
})

it('distinguishes pending and failed pricing requests from an unset price', async () => {
  let rejectPricing: (reason: Error) => void = () => {}
  const pricing = new Promise<ModelPricingConfig>((_resolve, reject) => {
    rejectPricing = reject
  })
  await renderList([channel], { pricing, waitForPricing: false })
  expect(screen.getByText('Loading...')).toBeVisible()
  expect(screen.queryByText('Unset price')).not.toBeInTheDocument()
  await act(async () => rejectPricing(new Error('pricing unavailable')))
  expect(await screen.findByText('Failed to load model pricing')).toBeVisible()
  expect(screen.queryByText('Unset price')).not.toBeInTheDocument()
})
