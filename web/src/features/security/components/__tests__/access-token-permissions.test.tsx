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
import { describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import type { AccessTokenItem } from '../../api'
import {
  tokenServer,
  tokenItem,
  verifyPassword,
  verifyCalls,
  renderCard,
} from './access-tokens-card-fixture'

async function openEdit(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole('button', { name: 'Open menu' }))
  await user.click(await screen.findByRole('menuitem', { name: 'Edit' }))
  return screen.findByRole('dialog', { name: 'Edit access token' })
}

function permission(container: HTMLElement, action: string) {
  return within(
    within(container).getByRole('group', { name: 'API keys' })
  ).getByRole('button', { name: action })
}

function mockPatch(item: AccessTokenItem) {
  return vi.spyOn(api, 'patch').mockResolvedValue({
    data: { success: true, data: item },
  })
}

describe('access tokens card', () => {
  it('renames a token without identity verification and blocks a second save while it runs', async () => {
    tokenServer.list = { items: [tokenItem({ id: 7 })], legacy: null }
    let complete!: () => void
    const saved = new Promise<{
      data: { success: boolean; data: AccessTokenItem }
    }>((resolve) => {
      complete = () =>
        resolve({
          data: { success: true, data: tokenItem({ id: 7, name: 'renamed' }) },
        })
    })
    const patch = vi.spyOn(api, 'patch').mockReturnValue(saved)
    renderCard()
    const user = userEvent.setup()
    const dialog = await openEdit(user)
    const input = within(dialog).getByLabelText('Token name')
    expect(input).toHaveValue('deploy script')
    await user.clear(input)
    await user.type(input, '  renamed  ')
    const save = within(dialog).getByRole('button', { name: 'Save' })
    await user.click(save)
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith(
        '/api/user/access_tokens/7',
        { name: 'renamed' },
        expect.anything()
      )
    )
    await waitFor(() => expect(save).toBeDisabled())
    expect(verifyCalls()).toHaveLength(0)
    complete()
    expect(await screen.findByText('Saved successfully')).toBeVisible()
    expect(patch).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit access token' })
      ).not.toBeInTheDocument()
    )
  })

  it('saves a permission change with a proof bound to the token and the new grant', async () => {
    tokenServer.list = { items: [tokenItem({ id: 7 })], legacy: null }
    const scopes = ['tokens:read', 'tokens:write']
    const patch = mockPatch(tokenItem({ id: 7, scopes }))
    renderCard()
    const user = userEvent.setup()
    const dialog = await openEdit(user)
    expect(
      within(dialog).getByText(
        'Saving permission changes requires security verification'
      )
    ).toBeVisible()
    expect(permission(dialog, 'View')).toHaveAttribute('aria-pressed', 'true')
    await user.click(permission(dialog, 'Edit'))
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await verifyPassword(user)
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith(
        '/api/user/access_tokens/7',
        { name: 'deploy script', scopes },
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'one-use-proof-1' },
          singleUseAuthorization: true,
        })
      )
    )
    expect(verifyCalls()).toEqual([
      expect.objectContaining({
        scope: 'access_token.update',
        context: { token_id: 7, scopes },
      }),
    ])
    expect(await screen.findByText('Saved successfully')).toBeVisible()
    await waitFor(() =>
      expect(
        screen.queryByRole('dialog', { name: 'Edit access token' })
      ).not.toBeInTheDocument()
    )
  })

  it('keeps the edited permissions and saves nothing when verification is cancelled', async () => {
    tokenServer.list = { items: [tokenItem({ id: 7 })], legacy: null }
    const patch = mockPatch(tokenItem({ id: 7 }))
    renderCard()
    const user = userEvent.setup()
    const dialog = await openEdit(user)
    await user.click(permission(dialog, 'Edit'))
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await screen.findByLabelText('Password', { selector: 'input' })
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    const restored = await screen.findByRole('dialog', {
      name: 'Edit access token',
    })
    expect(permission(restored, 'Edit')).toHaveAttribute('aria-pressed', 'true')
    expect(patch).not.toHaveBeenCalled()
    expect(verifyCalls()).toHaveLength(0)
  })

  it('keeps permissions the catalog no longer offers on a rename and leaves them out of a new grant', async () => {
    tokenServer.list = {
      items: [tokenItem({ id: 7, scopes: ['retired:write'] })],
      legacy: null,
    }
    const patch = mockPatch(tokenItem({ id: 7, name: 'renamed' }))
    renderCard()
    const user = userEvent.setup()
    const dialog = await openEdit(user)
    expect(permission(dialog, 'View')).toHaveAttribute('aria-pressed', 'false')
    const input = within(dialog).getByLabelText('Token name')
    await user.clear(input)
    await user.type(input, 'renamed')
    tokenServer.list = {
      items: [tokenItem({ id: 7, name: 'renamed', scopes: ['retired:write'] })],
      legacy: null,
    }
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith(
        '/api/user/access_tokens/7',
        { name: 'renamed' },
        expect.anything()
      )
    )
    expect(verifyCalls()).toHaveLength(0)

    expect(await screen.findByText('renamed')).toBeVisible()
    const regrant = await openEdit(user)
    await user.click(permission(regrant, 'View'))
    await user.click(within(regrant).getByRole('button', { name: 'Save' }))
    await verifyPassword(user)
    await waitFor(() =>
      expect(patch).toHaveBeenLastCalledWith(
        '/api/user/access_tokens/7',
        { name: 'renamed', scopes: ['tokens:read'] },
        expect.objectContaining({ singleUseAuthorization: true })
      )
    )
    expect(verifyCalls()).toEqual([
      expect.objectContaining({
        scope: 'access_token.update',
        context: { token_id: 7, scopes: ['tokens:read'] },
      }),
    ])
  })

  it('does not save a change that removes every permission', async () => {
    tokenServer.list = { items: [tokenItem({ id: 7 })], legacy: null }
    const patch = mockPatch(tokenItem({ id: 7 }))
    renderCard()
    const user = userEvent.setup()
    const dialog = await openEdit(user)
    await user.click(permission(dialog, 'View'))
    await user.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(
      await within(dialog).findByText('Select at least one permission')
    ).toBeVisible()
    expect(patch).not.toHaveBeenCalled()
    expect(verifyCalls()).toHaveLength(0)
  })
})
