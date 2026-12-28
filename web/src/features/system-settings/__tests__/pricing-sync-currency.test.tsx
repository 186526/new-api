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
import { act, screen, within, waitFor } from '@testing-library/react'
import { expect, it, vi } from 'vitest'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { renderAdjustmentSync } from './pricing-sync-fixture'

it('applies bulk changes only to existing selections, allows row overrides and saves the frozen preview', async () => {
  const { user, patch } = await renderAdjustmentSync()
  await user.click(
    await screen.findByRole('checkbox', {
      name: 'Select price for a from Upstream(7)',
    })
  )
  await user.click(
    screen.getByRole('checkbox', {
      name: 'Select price for b from Upstream(7)',
    })
  )
  expect(
    screen.getByRole('button', {
      name: 'Price adjustment for a from Upstream(7)',
    })
  ).toHaveAttribute('title', 'Keep source price')
  await user.click(
    screen.getByRole('combobox', { name: 'Set selected prices' })
  )
  await user.click(
    screen.getByRole('option', { name: 'Divide by exchange rate (÷ 7)' })
  )
  await user.click(
    screen.getByRole('checkbox', {
      name: 'Select price for c from Upstream(7)',
    })
  )
  expect(
    screen.getByRole('button', {
      name: 'Price adjustment for c from Upstream(7)',
    })
  ).toHaveAttribute('title', 'Keep source price')
  await user.click(
    screen.getByRole('button', {
      name: 'Price adjustment for b from Upstream(7)',
    })
  )
  await user.click(
    screen.getByRole('menuitemradio', {
      name: 'Multiply by exchange rate (× 7)',
    })
  )
  await user.type(screen.getByRole('textbox', { name: 'Search models' }), 'a')
  await waitFor(() =>
    expect(
      screen.queryByRole('button', {
        name: 'Price adjustment for b from Upstream(7)',
      })
    ).not.toBeInTheDocument()
  )
  await user.clear(screen.getByRole('textbox', { name: 'Search models' }))
  expect(
    await screen.findByRole('button', {
      name: 'Price adjustment for b from Upstream(7)',
    })
  ).toHaveAttribute('title', 'Multiply by exchange rate (× 7)')
  await user.click(screen.getByRole('button', { name: 'Apply Sync' }))
  const dialog = screen.getByRole('alertdialog', {
    name: 'Preview price changes',
  })
  const rowA = within(dialog).getByText('a').closest('tr')
  expect(rowA).toHaveTextContent('Per-request: $1')
  expect(rowA).toHaveTextContent('Per-request: ¥7')
  expect(within(dialog).getByText('b').closest('tr')).toHaveTextContent(
    'Input: $49'
  )
  expect(within(dialog).getByText('c').closest('tr')).toHaveTextContent(
    'Per-request: $21'
  )
  await act(async () =>
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'CNY',
        usdExchangeRate: 8,
      },
    })
  )
  expect(
    within(dialog).getByText('Current exchange rate: 1 USD = 7 CNY')
  ).toBeVisible()
  await user.click(
    within(dialog).getByRole('button', { name: 'Confirm Changes' })
  )
  await waitFor(() =>
    expect(patch).toHaveBeenCalledWith('/api/option/model_pricing', {
      changes: expect.arrayContaining([
        {
          model_name: 'a',
          expected_version: 'empty',
          pricing: { 'billing_setting.billing_mode': 'ratio', ModelPrice: 1 },
        },
        {
          model_name: 'b',
          expected_version: 'empty',
          pricing: {
            'billing_setting.billing_mode': 'ratio',
            ModelRatio: 24.5,
            CompletionRatio: 4,
            CacheRatio: 0,
          },
        },
        {
          model_name: 'c',
          expected_version: 'empty',
          pricing: { 'billing_setting.billing_mode': 'ratio', ModelPrice: 21 },
        },
      ]),
    })
  )
  expect(patch.mock.calls[0][1]).toHaveProperty('changes.length', 3)
})

it('does not compound repeated bulk conversion and resets adjustments when switching sources or clearing selection', async () => {
  const { user } = await renderAdjustmentSync()
  await user.click(
    await screen.findByRole('checkbox', {
      name: 'Select price for a from Upstream(7)',
    })
  )
  for (let i = 0; i < 2; i++) {
    await user.click(
      screen.getByRole('combobox', { name: 'Set selected prices' })
    )
    await user.click(
      screen.getByRole('option', { name: 'Divide by exchange rate (÷ 7)' })
    )
  }
  await user.click(screen.getByRole('button', { name: 'Apply Sync' }))
  expect(
    within(screen.getByRole('alertdialog')).getByText(/Per-request: \$1/)
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Cancel' }))
  await user.click(
    screen.getByRole('checkbox', {
      name: 'Select price for a from alternative',
    })
  )
  expect(
    screen.getByRole('button', {
      name: 'Price adjustment for a from alternative',
    })
  ).toHaveAttribute('title', 'Keep source price')
  await user.click(
    screen.getByRole('button', {
      name: 'Price adjustment for a from alternative',
    })
  )
  await user.click(
    screen.getByRole('menuitemradio', {
      name: 'Multiply by exchange rate (× 7)',
    })
  )
  await user.click(screen.getByRole('button', { name: 'Clear selection' }))
  expect(
    screen.getByRole('combobox', { name: 'Set selected prices' })
  ).toBeDisabled()
  await user.click(
    screen.getByRole('checkbox', {
      name: 'Select price for a from alternative',
    })
  )
  expect(
    screen.getByRole('button', {
      name: 'Price adjustment for a from alternative',
    })
  ).toHaveAttribute('title', 'Keep source price')
})

it('allows matching prices to be selected and adjusted in the mobile list', async () => {
  const original = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...original(query),
    matches: query === '(max-width: 640px)',
  }))
  const { user, patch } = await renderAdjustmentSync({
    same: {
      current: { model_price: 7 },
      upstreams: { 'Upstream(7)': { model_price: 7 } },
    },
  })
  expect(
    screen.queryByRole('checkbox', {
      name: 'Select price for same from Upstream(7)',
    })
  ).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('checkbox', { name: 'Show models with matching prices' })
  )
  await user.click(
    screen.getByRole('checkbox', {
      name: 'Select price for same from Upstream(7)',
    })
  )
  const selector = screen.getByRole('button', {
    name: 'Price adjustment for same from Upstream(7)',
  })
  selector.focus()
  await user.keyboard('{Enter}')
  await user.click(
    screen.getByRole('menuitemradio', { name: 'Divide by exchange rate (÷ 7)' })
  )
  await user.click(screen.getByRole('button', { name: 'Apply Sync' }))
  expect(screen.getByRole('alertdialog')).toHaveTextContent('Per-request: $1')
  await user.click(screen.getByRole('button', { name: 'Confirm Changes' }))
  await waitFor(() => expect(patch).toHaveBeenCalled())
})

it('blocks unsupported expressions until restored and disables conversion for invalid site rates', async () => {
  const { user } = await renderAdjustmentSync({
    custom: {
      current: {},
      upstreams: {
        'Upstream(7)': {
          billing_mode: 'tiered_expr',
          billing_expr: 'max(p * 7, 10)',
        },
      },
    },
  })
  await user.click(
    await screen.findByRole('checkbox', {
      name: 'Select price for custom from Upstream(7)',
    })
  )
  await user.click(
    screen.getByRole('button', {
      name: 'Price adjustment for custom from Upstream(7)',
    })
  )
  await user.click(
    screen.getByRole('menuitemradio', { name: 'Divide by exchange rate (÷ 7)' })
  )
  expect(screen.getByRole('alert')).toHaveTextContent(
    'This expression cannot be adjusted automatically.'
  )
  expect(screen.getByRole('button', { name: 'Apply Sync' })).toBeDisabled()
  await user.click(
    screen.getByRole('button', {
      name: 'Price adjustment for custom from Upstream(7)',
    })
  )
  await user.click(
    screen.getByRole('menuitemradio', { name: 'Keep source price' })
  )
  expect(screen.getByRole('button', { name: 'Apply Sync' })).toBeEnabled()
  await act(async () =>
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'CNY',
        usdExchangeRate: 0,
      },
    })
  )
  await user.click(
    screen.getByRole('combobox', { name: 'Set selected prices' })
  )
  expect(
    screen.getByRole('option', { name: /Divide by exchange rate/ })
  ).toHaveAttribute('aria-disabled', 'true')
  expect(
    screen.getByRole('option', { name: 'Keep source price' })
  ).not.toHaveAttribute('aria-disabled', 'true')
})

it('uses the custom currency rate and blocks an invalid rate after a conversion is selected', async () => {
  const { user } = await renderAdjustmentSync()
  await act(async () =>
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'CUSTOM',
        customCurrencySymbol: '€',
        customCurrencyExchangeRate: 2,
        usdExchangeRate: 7,
      },
    })
  )
  await user.click(
    await screen.findByRole('checkbox', {
      name: 'Select price for a from Upstream(7)',
    })
  )
  await user.click(
    screen.getByRole('button', {
      name: 'Price adjustment for a from Upstream(7)',
    })
  )
  await user.click(
    screen.getByRole('menuitemradio', { name: 'Divide by exchange rate (÷ 2)' })
  )
  await user.click(screen.getByRole('button', { name: 'Apply Sync' }))
  const dialog = screen.getByRole('alertdialog')
  expect(dialog).toHaveTextContent('Per-request: $3.5')
  expect(dialog).toHaveTextContent('Per-request: €7')
  await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await act(async () =>
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'CUSTOM',
        customCurrencySymbol: '€',
        customCurrencyExchangeRate: 0,
      },
    })
  )
  expect(screen.getByRole('alert')).toHaveTextContent(
    'A valid site exchange rate is required.'
  )
  expect(screen.getByRole('button', { name: 'Apply Sync' })).toBeDisabled()
  await user.click(
    screen.getByRole('button', {
      name: 'Price adjustment for a from Upstream(7)',
    })
  )
  await user.click(
    screen.getByRole('menuitemradio', { name: 'Keep source price' })
  )
  expect(screen.getByRole('button', { name: 'Apply Sync' })).toBeEnabled()
})

it('adjusts a price from its source cell without expanding the model column or requiring prior selection', async () => {
  const { user } = await renderAdjustmentSync()
  const button = await screen.findByRole('button', {
    name: 'Price adjustment for a from Upstream(7)',
  })
  const row = button.closest('tr')
  expect(row).not.toBeNull()
  expect(button.closest('td')).toHaveTextContent('$7')
  expect(
    screen.queryByRole('combobox', { name: /Price adjustment for/ })
  ).not.toBeInTheDocument()
  expect(screen.queryByText('Final saved price')).not.toBeInTheDocument()
  await user.click(button)
  expect(
    screen.getByRole('menuitemradio', { name: 'Keep source price' })
  ).toHaveAttribute('aria-checked', 'true')
  await user.keyboard('{Escape}')
  expect(
    screen.getByRole('checkbox', {
      name: 'Select price for a from Upstream(7)',
    })
  ).not.toBeChecked()
  expect(button).toHaveFocus()
  await user.click(button)
  await user.click(
    screen.getByRole('menuitemradio', { name: 'Divide by exchange rate (÷ 7)' })
  )
  expect(
    screen.getByRole('checkbox', {
      name: 'Select price for a from Upstream(7)',
    })
  ).toBeChecked()
  expect(button).toHaveTextContent('÷ 7')
  expect(button.closest('td')).toHaveTextContent('$1')
  expect(button.closest('td')).not.toHaveTextContent('$7')
  expect(screen.getByText('a').closest('td')).not.toHaveTextContent('÷ 7')
  expect(screen.queryByText('Final saved price')).not.toBeInTheDocument()
  await user.click(button)
  expect(
    screen.getByRole('menuitemradio', { name: 'Divide by exchange rate (÷ 7)' })
  ).toHaveAttribute('aria-checked', 'true')
  await user.click(
    screen.getByRole('menuitemradio', { name: 'Keep source price' })
  )
  expect(button.closest('td')).toHaveTextContent('$7')
  expect(button).toHaveAttribute('title', 'Keep source price')
})

it('applies multiply and divide shortcuts to selected models across filters without affecting later selections', async () => {
  const { user } = await renderAdjustmentSync()
  const multiply = screen.getByRole('button', {
    name: 'Multiply by exchange rate (× 7)',
  })
  const divide = screen.getByRole('button', {
    name: 'Divide by exchange rate (÷ 7)',
  })
  expect(multiply).toBeDisabled()
  expect(divide).toBeDisabled()
  await user.click(
    await screen.findByRole('checkbox', {
      name: 'Select price for a from Upstream(7)',
    })
  )
  await user.click(
    screen.getByRole('checkbox', {
      name: 'Select price for b from Upstream(7)',
    })
  )
  await user.type(screen.getByRole('textbox', { name: 'Search models' }), 'a')
  await waitFor(() =>
    expect(
      screen.queryByRole('checkbox', {
        name: 'Select price for b from Upstream(7)',
      })
    ).not.toBeInTheDocument()
  )
  await user.click(multiply)
  expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', {
      name: 'Price adjustment for a from Upstream(7)',
    })
  ).toHaveAttribute('title', 'Multiply by exchange rate (× 7)')
  await user.click(divide)
  await user.click(divide)
  await user.clear(screen.getByRole('textbox', { name: 'Search models' }))
  expect(
    await screen.findByRole('button', {
      name: 'Price adjustment for b from Upstream(7)',
    })
  ).toHaveAttribute('title', 'Divide by exchange rate (÷ 7)')
  await user.click(
    screen.getByRole('checkbox', {
      name: 'Select price for c from Upstream(7)',
    })
  )
  expect(
    screen.getByRole('button', {
      name: 'Price adjustment for c from Upstream(7)',
    })
  ).toHaveAttribute('title', 'Keep source price')
  await user.click(screen.getByRole('button', { name: 'Apply Sync' }))
  const dialog = screen.getByRole('alertdialog')
  expect(within(dialog).getByText('a').closest('tr')).toHaveTextContent(
    'Per-request: $1'
  )
  expect(within(dialog).getByText('b').closest('tr')).toHaveTextContent(
    'Input: $1'
  )
  expect(within(dialog).getByText('c').closest('tr')).toHaveTextContent(
    'Per-request: $21'
  )
})

it('disables both batch shortcuts when the configured exchange rate becomes invalid', async () => {
  const { user } = await renderAdjustmentSync()
  await user.click(
    await screen.findByRole('checkbox', {
      name: 'Select price for a from Upstream(7)',
    })
  )
  await act(async () =>
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType: 'CNY',
        usdExchangeRate: 0,
      },
    })
  )
  expect(
    screen.getByRole('button', { name: /Multiply by exchange rate/ })
  ).toBeDisabled()
  expect(
    screen.getByRole('button', { name: /Divide by exchange rate/ })
  ).toBeDisabled()
})
