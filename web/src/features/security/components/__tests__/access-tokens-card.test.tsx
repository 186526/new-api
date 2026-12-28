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
import { describe, expect, it } from 'vitest'

import { api } from '@/lib/api'

import {
  tokenServer,
  NOW,
  catalog,
  tokenItem,
  renderCard,
} from './access-tokens-card-fixture'

describe('access tokens card', () => {
  it('lists tokens with their permissions and expiry state', async () => {
    tokenServer.list = {
      items: [
        tokenItem({ id: 1, name: 'nightly export', expires_at: 0 }),
        tokenItem({
          id: 2,
          name: 'old script',
          expires_at: NOW - 60,
          scopes: ['tokens:read', 'retired:write'],
        }),
      ],
      legacy: null,
    }
    renderCard()
    expect(await screen.findByText('nightly export')).toBeVisible()
    expect(screen.getByText('Never expires')).toBeVisible()
    expect(screen.getByText('Expired')).toBeVisible()
    expect(screen.getAllByText('API keys')).toHaveLength(2)
    // A resource the catalog no longer offers is counted, never shown by key.
    expect(screen.getByText('+1')).toBeVisible()
    expect(screen.queryByText(/retired/)).not.toBeInTheDocument()
    expect(screen.getAllByText('Never used')).toHaveLength(2)
    expect(
      screen.getByRole('button', { name: 'Create access token' })
    ).toBeEnabled()
  })

  it('disables Edit while the permission catalog is loading or failed to load', async () => {
    tokenServer.list = { items: [tokenItem({ id: 7 })], legacy: null }
    let failCatalog!: (error: Error) => void
    tokenServer.catalogGate = new Promise((_, reject) => {
      failCatalog = reject
    })
    const client = renderCard()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Open menu' }))
    const edit = await screen.findByRole('menuitem', { name: 'Edit' })
    expect(edit).toHaveAttribute('aria-disabled', 'true')
    failCatalog(new Error('offline'))
    await waitFor(() =>
      expect(
        client.getQueryState(['security', 'access-tokens', 'catalog', 1])
          ?.status
      ).toBe('error')
    )
    expect(screen.getByRole('menuitem', { name: 'Edit' })).toHaveAttribute(
      'aria-disabled',
      'true'
    )
  })

  it('shows an empty state when there are no tokens', async () => {
    renderCard()
    expect(await screen.findByText('No access tokens')).toBeVisible()
  })

  it('shows the legacy stop date and offers revocation and records for it', async () => {
    tokenServer.list = {
      items: [],
      legacy: {
        token_hint: 'Zz99',
        token_ref: 'b'.repeat(64),
        created_at: null,
        last_used_at: null,
        last_used_ip: '',
        retire_at: NOW + 10 * 24 * 60 * 60,
      },
    }
    renderCard()
    expect(await screen.findByText('Legacy token')).toBeVisible()
    expect(
      screen.getByText(/^The legacy token stops working on .+\. Create a new/)
    ).toBeVisible()
    expect(screen.getByText('…Zz99')).toBeVisible()
    expect(
      screen.queryByRole('button', { name: /Regenerate|Generate/ })
    ).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Revoke' })).toBeVisible()
    const [, legacyRecords] = screen.getAllByRole('button', {
      name: 'Access records',
    })
    await userEvent.click(legacyRecords)
    await screen.findByRole('dialog', { name: 'Access records' })
    await waitFor(() =>
      expect(api.get).toHaveBeenCalledWith('/api/audit/self', {
        params: expect.objectContaining({
          category: 'access_token',
          token_ref: 'b'.repeat(64),
        }),
      })
    )
  })

  it('disables creation at the token limit', async () => {
    tokenServer.list = {
      items: Array.from({ length: catalog.max_tokens }, (_, index) =>
        tokenItem({ id: index + 1, name: `token ${index + 1}` })
      ),
      legacy: null,
    }
    renderCard()
    expect(await screen.findByText('token 20')).toBeVisible()
    expect(
      screen.getByRole('button', { name: 'Create access token' })
    ).toBeDisabled()
    expect(
      screen.getByText('You can create up to 20 access tokens')
    ).toBeVisible()
  })

  it('load failures offer retry without claiming there are no tokens', async () => {
    tokenServer.listFailure = new Error('offline')
    renderCard()
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Failed to load access tokens'
    )
    expect(screen.queryByText('No access tokens')).not.toBeInTheDocument()
    tokenServer.listFailure = null
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('No access tokens')).toBeVisible()
  })

  it('opens access records for every token or for one token', async () => {
    tokenServer.list = {
      items: [tokenItem({ id: 7, token_ref: 'c'.repeat(64) })],
      legacy: null,
    }
    renderCard()
    const user = userEvent.setup()
    const trigger = await screen.findByRole('button', {
      name: 'Access records',
    })
    trigger.focus()
    await user.keyboard('{Enter}')
    const sheet = await screen.findByRole('dialog', { name: 'Access records' })
    expect(sheet).toHaveClass('w-full', 'sm:max-w-5xl')
    await waitFor(() =>
      expect(api.get).toHaveBeenCalledWith('/api/audit/self', {
        params: expect.objectContaining({ category: 'access_token' }),
      })
    )
    expect(api.get).not.toHaveBeenCalledWith('/api/audit/self', {
      params: expect.objectContaining({ token_ref: expect.anything() }),
    })
    expect(api.get).not.toHaveBeenCalledWith('/api/audit', expect.anything())
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(trigger).toHaveFocus()

    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(
      await screen.findByRole('menuitem', { name: 'Access records' })
    )
    const tokenSheet = await screen.findByRole('dialog', {
      name: 'Access records',
    })
    expect(
      within(tokenSheet).getByRole('combobox', { name: 'Token scope' })
    ).toHaveValue('Current token')
    await waitFor(() =>
      expect(api.get).toHaveBeenLastCalledWith('/api/audit/self', {
        params: expect.objectContaining({
          category: 'access_token',
          token_ref: 'c'.repeat(64),
        }),
      })
    )
  })
})
