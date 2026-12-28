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
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { describe, expect, test, vi } from 'vitest'

import { ROLE } from '@/lib/roles'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import { useSystemUpdateStore } from '../store'
import { SystemUpdateAction } from '../system-update-action'
import { SYSTEM_UPDATE_INTERVAL } from '../use-system-update'
import {
  release,
  fetchMock,
  client,
  respondWithRelease,
  updateWrapper,
} from './update-checking-fixture'

describe('administrator update entry', () => {
  test.each([null, ROLE.USER])(
    'hides the entry and makes no release request for role %s',
    (role) => {
      useAuthStore
        .getState()
        .auth.setUser(role === null ? null : { id: 2, username: 'user', role })
      render(
        <>
          <SystemUpdateAction />
          <SystemUpdateAction presentation='version' />
        </>,
        { wrapper: updateWrapper }
      )
      expect(screen.queryByRole('button')).not.toBeInTheDocument()
      expect(fetchMock).not.toHaveBeenCalled()
    }
  )

  test.each([ROLE.ADMIN, ROLE.SUPER_ADMIN])(
    'automatically shows the update indicator for administrator role %s without opening a dialog',
    async (role) => {
      useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role })
      render(<SystemUpdateAction />, { wrapper: updateWrapper })
      const button = await screen.findByRole('button', {
        name: 'New version available: v1.0.0-rc.36',
      })
      expect(button).toHaveAttribute('aria-haspopup', 'dialog')
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      expect(fetchMock).toHaveBeenCalledTimes(1)
      const [url, options] = fetchMock.mock.calls[0]
      expect(String(url)).toBe(
        'https://api.github.com/repos/QuantumNous/new-api/releases?per_page=100'
      )
      expect(options?.credentials).toBe('omit')
      expect(options?.headers).toEqual({
        Accept: 'application/vnd.github+json',
      })
    }
  )

  test('shares results across update controls, opens release details by keyboard and returns focus on Escape', async () => {
    const user = userEvent.setup()
    render(
      <>
        <SystemUpdateAction presentation='version' />
        <SystemUpdateAction compact={false} />
      </>,
      { wrapper: updateWrapper }
    )
    const buttons = await screen.findAllByRole('button', {
      name: /New version available: v1\.0\.0-rc\.36/,
    })
    expect(buttons).toHaveLength(2)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(within(buttons[0]).getByText('v1.0.0-rc.35')).toHaveClass('truncate')
    expect(within(buttons[0]).getByText('Update available')).toHaveClass(
      'hidden',
      '@min-[22rem]/system-brand:inline-flex'
    )
    expect(within(buttons[1]).getByText('Update available')).not.toHaveClass(
      'hidden'
    )

    buttons[0].focus()
    await user.keyboard('{Enter}')
    const dialog = await screen.findByRole('dialog', { name: 'System updates' })
    expect(await within(dialog).findByText(release.body)).toBeInTheDocument()
    expect(within(dialog).getByText('Pre-release')).toBeInTheDocument()
    expect(within(dialog).getByText('Published at')).toBeInTheDocument()
    expect(
      within(dialog).queryByText(
        'Checks hourly while you are online, including pre-releases.'
      )
    ).not.toBeInTheDocument()
    expect(
      within(dialog).queryByText('Last successful check')
    ).not.toBeInTheDocument()
    expect(
      within(dialog).getByRole('link', { name: 'Go to GitHub' })
    ).toHaveAttribute(
      'href',
      'https://github.com/QuantumNous/new-api/releases/tag/v1.0.0-rc.36'
    )
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(buttons[0]).toHaveFocus()
  })

  test('does not suggest a downgrade and updates every entry after a manual recheck', async () => {
    const user = userEvent.setup()
    client.setQueryData(STATUS_QUERY_KEY, { version: 'v1.0.0-rc.37' })
    render(
      <>
        <SystemUpdateAction />
        <SystemUpdateAction compact={false} />
      </>,
      { wrapper: updateWrapper }
    )
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1))
    await user.click(
      screen.getAllByRole('button', { name: 'Check for updates' })[0]
    )
    expect(
      await screen.findByText('No newer version available.')
    ).toBeInTheDocument()
    respondWithRelease('v1.0.0-rc.38')
    await user.click(screen.getByRole('button', { name: 'Check again' }))
    expect(
      await screen.findByText('New version available: v1.0.0-rc.38', {
        selector: 'p',
      })
    ).toBeInTheDocument()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(
      screen.getAllByRole('button', {
        name: 'New version available: v1.0.0-rc.38',
      })
    ).toHaveLength(2)

    act(() =>
      client.setQueryData(STATUS_QUERY_KEY, { version: 'v1.0.0-rc.38' })
    )
    expect(
      await screen.findAllByRole('button', { name: 'Check for updates' })
    ).toHaveLength(2)
  })

  test.each(['', 'v0.0.0'])(
    'shows an unknown current version for %s and allows ignoring the fetched release',
    async (version) => {
      const user = userEvent.setup()
      client.setQueryData(STATUS_QUERY_KEY, { version })
      render(<SystemUpdateAction presentation='version' />, {
        wrapper: updateWrapper,
      })
      const trigger = screen.getByRole('button', {
        name: 'System updates, current version: Unknown version',
      })
      await user.click(trigger)
      const dialog = screen.getByRole('dialog')
      expect(within(dialog).getByText('Unknown version')).toBeInTheDocument()
      expect(
        await within(dialog).findByRole('link', { name: 'Go to GitHub' })
      ).toBeInTheDocument()
      expect(
        within(dialog).queryByText('Unable to compare versions')
      ).not.toBeInTheDocument()
      expect(
        within(dialog).queryByText('No newer version available.')
      ).not.toBeInTheDocument()
      await user.click(
        within(dialog).getByRole('button', { name: 'Ignore this version' })
      )
      expect(
        within(dialog).getByText('This version is ignored')
      ).toBeInTheDocument()
      expect(trigger).not.toHaveAttribute(
        'title',
        expect.stringContaining('New version available')
      )
    }
  )

  test('ignores and restores reminders in every entry while keeping release details open', async () => {
    const user = userEvent.setup()
    render(
      <>
        <SystemUpdateAction presentation='version' />
        <SystemUpdateAction compact={false} />
      </>,
      { wrapper: updateWrapper }
    )
    const triggers = await screen.findAllByRole('button', {
      name: /New version available: v1\.0\.0-rc\.36/,
    })
    await user.click(triggers[0])
    const dialog = screen.getByRole('dialog')
    within(dialog).getByRole('button', { name: 'Ignore this version' }).focus()
    await user.keyboard('{Enter}')
    expect(dialog).toBeInTheDocument()
    expect(
      within(dialog).getByText('This version is ignored')
    ).toBeInTheDocument()
    for (const trigger of triggers) {
      expect(
        within(trigger).queryByText('Update available')
      ).not.toBeInTheDocument()
      expect(
        within(trigger).getByRole('status', { hidden: true })
      ).toBeEmptyDOMElement()
      expect(trigger).not.toHaveAttribute(
        'title',
        expect.stringContaining('New version available')
      )
    }
    expect(
      within(dialog).getByRole('link', { name: 'Go to GitHub' })
    ).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(triggers[0]).toHaveFocus()
    await user.keyboard('{Enter}')
    await user.click(
      screen.getByRole('button', { name: 'Restore notifications' })
    )
    expect(
      screen.queryByText('This version is ignored')
    ).not.toBeInTheDocument()
    for (const trigger of triggers) {
      expect(within(trigger).getByText('Update available')).toBeInTheDocument()
      expect(
        within(trigger).getByRole('status', { hidden: true })
      ).toHaveTextContent('New version available: v1.0.0-rc.36')
    }
  })

  test('keeps the previous release on automatic failure and reports a failed manual check once', async () => {
    const user = userEvent.setup()
    const oldCheck = Date.now() - SYSTEM_UPDATE_INTERVAL - 1
    useSystemUpdateStore.getState().setSnapshot({
      release,
      lastCheckedAt: oldCheck,
      lastAttemptAt: oldCheck,
      error: null,
    })
    fetchMock.mockImplementation(async () => new Response('', { status: 429 }))
    const toastError = vi.spyOn(toast, 'error')
    render(<SystemUpdateAction />, { wrapper: updateWrapper })
    await waitFor(() =>
      expect(useSystemUpdateStore.getState().snapshot?.error).toBe('rate-limit')
    )
    expect(toastError).not.toHaveBeenCalled()
    await user.click(
      screen.getByRole('button', {
        name: 'New version available: v1.0.0-rc.36',
      })
    )
    expect(
      screen.getByText('Showing the last successfully checked release.')
    ).toBeInTheDocument()
    expect(useSystemUpdateStore.getState().snapshot?.lastCheckedAt).toBe(
      oldCheck
    )
    await user.click(screen.getByRole('button', { name: 'Check again' }))
    await waitFor(() => expect(toastError).toHaveBeenCalledTimes(1))
    expect(
      screen.getByText('GitHub rate limit reached. Try again later.')
    ).toBeInTheDocument()
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })
})

describe('version label presentation', () => {
  test('keeps the current version visible while checking and after finding no newer version', async () => {
    let finishRequest: ((response: Response) => void) | undefined
    fetchMock.mockImplementation(
      () =>
        new Promise((resolve) => {
          finishRequest = resolve
        })
    )
    client.setQueryData(STATUS_QUERY_KEY, { version: release.tag_name })
    render(<SystemUpdateAction presentation='version' />, {
      wrapper: updateWrapper,
    })
    const trigger = screen.getByRole('button', {
      name: 'System updates, current version: v1.0.0-rc.36',
    })
    expect(trigger).toHaveAttribute('aria-busy', 'true')
    expect(within(trigger).getByText(release.tag_name)).toBeInTheDocument()
    expect(
      within(trigger).queryByText('Check for updates')
    ).not.toBeInTheDocument()
    await act(async () => {
      finishRequest?.(new Response(JSON.stringify([release])))
    })
    await waitFor(() => expect(trigger).toHaveAttribute('aria-busy', 'false'))
    expect(within(trigger).getByText(release.tag_name)).toBeInTheDocument()
    expect(
      within(trigger).queryByText('Update available')
    ).not.toBeInTheDocument()
  })

  test('shows an unknown-version label when the server has not supplied a version', async () => {
    client.setQueryData(STATUS_QUERY_KEY, { version: '' })
    render(<SystemUpdateAction presentation='version' />, {
      wrapper: updateWrapper,
    })
    const trigger = screen.getByRole('button', {
      name: 'System updates, current version: Unknown version',
    })
    expect(within(trigger).getByText('Unknown version')).toBeInTheDocument()
    await waitFor(() => expect(trigger).toHaveAttribute('aria-busy', 'false'))
    expect(
      within(trigger).queryByText('Update available')
    ).not.toBeInTheDocument()
  })

  test('retains the version after a failed check and exposes the error in its tooltip and details', async () => {
    const user = userEvent.setup()
    fetchMock.mockResolvedValue(new Response('', { status: 429 }))
    render(<SystemUpdateAction presentation='version' />, {
      wrapper: updateWrapper,
    })
    const trigger = await screen.findByRole('button', {
      name: /System updates, current version: v1\.0\.0-rc\.35.*Failed to check for updates/s,
    })
    expect(within(trigger).getByText('v1.0.0-rc.35')).toBeInTheDocument()
    expect(trigger).toHaveAttribute(
      'title',
      expect.stringContaining('Failed to check for updates')
    )
    await user.click(trigger)
    expect(
      screen.getByText('GitHub rate limit reached. Try again later.')
    ).toBeInTheDocument()
  })

  test('keeps a long version accessible in the tooltip while constraining its visible label', async () => {
    const version = 'v1.0.0+long-build-metadata-for-a-custom-deployment'
    client.setQueryData(STATUS_QUERY_KEY, { version })
    render(<SystemUpdateAction presentation='version' />, {
      wrapper: updateWrapper,
    })
    const trigger = screen.getByRole('button', {
      name: `System updates, current version: ${version}`,
    })
    expect(trigger).toHaveAttribute('title', expect.stringContaining(version))
    expect(within(trigger).getByText(version)).toHaveClass(
      'truncate',
      'max-w-32',
      'hidden',
      '@min-[22rem]/system-brand:inline'
    )
    await waitFor(() => expect(trigger).toHaveAttribute('aria-busy', 'false'))
  })
})
