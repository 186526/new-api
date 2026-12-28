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
// @vitest-environment-options {"url":"https://console.example.com:8443"}

import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { defaults, domainResponse } from './passkey-fixture'
import { Fixture } from './passkey-workspace'

describe('Passkey website guidance', () => {
  it('requires confirmation before replacing an automatically resolved domain and lets users cancel', async () => {
    const put = vi.spyOn(api, 'put').mockResolvedValue(domainResponse())
    const user = userEvent.setup()
    render(<Fixture />)
    await user.type(
      screen.getByRole('textbox', { name: 'Primary Passkey domain' }),
      'example.com'
    )
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Change the Passkey domain?',
    })
    expect(dialog).toHaveTextContent(
      `Current domain: ${window.location.hostname}`
    )
    expect(dialog).toHaveTextContent('New domain: example.com')
    expect(put).toHaveBeenCalledTimes(1)
    expect(put.mock.calls[0]?.[1]).toMatchObject({ preview: true })
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(put).toHaveBeenCalledTimes(1)
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await user.click(
      await screen.findByRole('button', { name: 'Change domain' })
    )
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    expect(put).toHaveBeenCalledTimes(3)
    expect(put).toHaveBeenLastCalledWith(
      '/api/option/passkey/domains',
      {
        rp_id: 'example.com',
        legacy_rp_ids: '',
        origins: defaults['passkey.origins'],
        preview: false,
        removal_confirmation: 'reviewed-domains',
      },
      expect.any(Object)
    )
    expect(
      screen.getByRole('textbox', { name: 'Compatible Passkey domains' })
    ).toHaveValue(window.location.hostname)
  })

  it('shows the server resolved default before clearing an explicit domain', async () => {
    const put = vi.spyOn(api, 'put').mockResolvedValue(
      domainResponse({
        rp_id: '',
        previous_rp_id: 'example.com',
        effective_rp_id: window.location.hostname,
        legacy_rp_ids: 'example.com',
      })
    )
    const user = userEvent.setup()
    render(<Fixture rpId='example.com' />)
    await user.clear(
      screen.getByRole('textbox', { name: 'Primary Passkey domain' })
    )
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Change the Passkey domain?',
    })
    expect(dialog).toHaveTextContent('Current domain: example.com')
    expect(dialog).toHaveTextContent(`New domain: ${window.location.hostname}`)
    expect(put).toHaveBeenCalledTimes(1)
    expect(put.mock.calls[0]?.[1]).toMatchObject({ preview: true })
  })

  it('uses the server preview when the public effective domain could not be loaded', async () => {
    vi.mocked(api.get).mockRejectedValue(new Error('Offline'))
    const put = vi.spyOn(api, 'put').mockResolvedValue(domainResponse())
    const user = userEvent.setup()
    render(<Fixture />)
    await user.type(
      screen.getByRole('textbox', { name: 'Primary Passkey domain' }),
      'example.com'
    )
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    expect(await screen.findByRole('alertdialog')).toHaveTextContent(
      `Current domain: ${window.location.hostname}`
    )
    expect(put).toHaveBeenCalledTimes(1)
    expect(put.mock.calls[0]?.[1]).toMatchObject({ preview: true })
  })

  it('keeps a failed domain change available for retry without an unhandled rejection', async () => {
    const errorToast = vi.spyOn(toast, 'error')
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValueOnce(domainResponse())
      .mockRejectedValueOnce(new Error('Offline'))
      .mockResolvedValue(domainResponse())
    const user = userEvent.setup()
    render(<Fixture rpId={window.location.hostname} />)
    const input = screen.getByRole('textbox', {
      name: 'Primary Passkey domain',
    })
    await user.clear(input)
    await user.type(input, 'example.com')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await user.click(
      await screen.findByRole('button', { name: 'Change domain' })
    )
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(errorToast).toHaveBeenCalledTimes(1))
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Change domain' })
      ).toBeEnabled()
    )
    await user.click(screen.getByRole('button', { name: 'Change domain' }))
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    expect(put).toHaveBeenCalledTimes(3)
  })

  it('requires a new confirmation when the affected credential count changes', async () => {
    const errorToast = vi.spyOn(toast, 'error')
    const first = domainResponse({
      previous_rp_id: 'example.com',
      legacy_rp_ids: '',
      removed_rp_ids: ['www.example.com'],
      affected_credentials: 1,
      confirmation_required: true,
    })
    const updated = domainResponse({
      ...first.data.data,
      affected_credentials: 2,
      removal_confirmation: 'updated-impact',
    })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValueOnce(first)
      .mockResolvedValueOnce({
        data: {
          ...updated.data,
          success: false,
          code: 'PASSKEY_RP_ID_REMOVAL_CONFIRMATION_REQUIRED',
          message: 'Review the updated impact before confirming again.',
        },
      })
      .mockResolvedValueOnce(updated)
    const user = userEvent.setup()
    render(<Fixture rpId='example.com' legacy='www.example.com' />)
    await user.clear(
      screen.getByRole('textbox', { name: 'Compatible Passkey domains' })
    )
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Remove compatible Passkey domains?',
    })
    expect(dialog).toHaveTextContent('Passkeys known to use removed domains: 1')
    await user.click(
      within(dialog).getByRole('button', { name: 'Remove domains' })
    )
    expect(
      await within(dialog).findByText(
        'Passkeys known to use removed domains: 2'
      )
    ).toBeVisible()
    expect(within(dialog).getByRole('alert')).toHaveTextContent(
      'Review the updated impact before confirming again.'
    )
    await waitFor(() =>
      expect(
        within(dialog).getByRole('button', { name: 'Remove domains' })
      ).toBeEnabled()
    )
    await user.click(
      within(dialog).getByRole('button', { name: 'Remove domains' })
    )
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    expect(put).toHaveBeenCalledTimes(3)
    expect(put.mock.calls[2]?.[1]).toMatchObject({
      preview: false,
      removal_confirmation: 'updated-impact',
    })
    expect(errorToast).not.toHaveBeenCalled()
  })
})
