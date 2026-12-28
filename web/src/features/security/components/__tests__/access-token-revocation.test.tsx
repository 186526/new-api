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
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import {
  tokenServer,
  NOW,
  tokenItem,
  verifyPassword,
  verifyCalls,
  renderCard,
} from './access-tokens-card-fixture'

async function openRevoke(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole('button', { name: 'Open menu' }))
  await user.click(await screen.findByRole('menuitem', { name: 'Revoke' }))
  const confirmation = await screen.findByRole('alertdialog')
  await user.click(within(confirmation).getByRole('button', { name: 'Revoke' }))
}

describe('access tokens card', () => {
  it('revokes a token after confirmation with a proof bound to that token', async () => {
    tokenServer.list = { items: [tokenItem({ id: 7 })], legacy: null }
    renderCard()
    const user = userEvent.setup()
    await openRevoke(user)
    await verifyPassword(user)
    await waitFor(() =>
      expect(api.delete).toHaveBeenCalledWith(
        '/api/user/access_tokens/7',
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'one-use-proof-1' },
          singleUseAuthorization: true,
        })
      )
    )
    expect(verifyCalls()).toEqual([
      expect.objectContaining({
        scope: 'access_token.revoke',
        context: { token_id: 7 },
      }),
    ])
    expect(await screen.findByText('Access token revoked')).toBeVisible()
  })

  it('does not revoke when identity verification is cancelled', async () => {
    tokenServer.list = { items: [tokenItem({ id: 7 })], legacy: null }
    renderCard()
    const user = userEvent.setup()
    await openRevoke(user)
    await screen.findByLabelText('Password', { selector: 'input' })
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(
        screen.queryByLabelText('Password', { selector: 'input' })
      ).not.toBeInTheDocument()
    )
    expect(api.delete).not.toHaveBeenCalled()
    expect(verifyCalls()).toHaveLength(0)
    expect(screen.getByText('deploy script')).toBeVisible()
  })

  it('revokes the legacy token with a proof bound to the legacy token', async () => {
    tokenServer.list = {
      items: [],
      legacy: {
        token_hint: 'Zz99',
        token_ref: 'b'.repeat(64),
        created_at: NOW - 3600,
        last_used_at: NOW - 60,
        last_used_ip: '203.0.113.9',
        retire_at: NOW + 10 * 24 * 60 * 60,
      },
    }
    renderCard()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Revoke' }))
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Revoke',
      })
    )
    await verifyPassword(user)
    await waitFor(() =>
      expect(api.delete).toHaveBeenCalledWith(
        '/api/user/access_tokens/legacy',
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'one-use-proof-1' },
          singleUseAuthorization: true,
        })
      )
    )
    expect(verifyCalls()).toEqual([
      expect.objectContaining({
        scope: 'access_token.revoke',
        context: { legacy: true },
      }),
    ])
  })

  it('aborts a revocation when the active account changes', async () => {
    tokenServer.list = { items: [tokenItem({ id: 7 })], legacy: null }
    let complete!: (value: { data: { success: boolean; data: null } }) => void
    const pending = new Promise<{ data: { success: boolean; data: null } }>(
      (resolve) => {
        complete = resolve
      }
    )
    let signal: { readonly aborted: boolean } | undefined
    vi.mocked(api.delete).mockImplementation(async (_url, config) => {
      signal = config?.signal
      return pending
    })
    renderCard()
    const user = userEvent.setup()
    await openRevoke(user)
    await verifyPassword(user)
    await waitFor(() => expect(signal).toBeDefined())
    await act(async () => {
      useAuthStore
        .getState()
        .auth.setUser({ id: 2, username: 'other-user', role: 100 })
    })
    expect(signal?.aborted).toBe(true)
    await act(async () => {
      complete({ data: { success: true, data: null } })
      await pending
    })
    expect(screen.queryByText('Access token revoked')).not.toBeInTheDocument()
  })
})
