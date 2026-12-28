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
import { createHash, webcrypto } from 'node:crypto'

import { QueryObserver } from '@tanstack/react-query'
import { screen, waitFor, within, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import {
  api,
  source,
  renderDialog,
  confirmPermissions,
} from './marketplace-dialog-fixture'

test('selecting a historical version installs its source and hash', async () => {
  const user = userEvent.setup()
  vi.stubGlobal('crypto', webcrypto)
  vi.stubGlobal(
    'fetch',
    vi.fn(
      async (url: string) =>
        new Response(url.endsWith('old.js') ? 'const old = 0' : source)
    )
  )
  api.installMarketplacePlugin.mockResolvedValue({
    meta: { key: 'demo', name: 'Demo', version: '1.0' },
    plugin: { active: true },
  })
  renderDialog(false, undefined, true)
  const selector = screen.getByRole('combobox', { name: 'Select version' })
  expect(selector).toHaveValue('1.1 · Latest version')
  await user.click(selector)
  await user.click(screen.getByRole('option', { name: '1.0' }))
  const install = screen.getByRole('button', { name: 'Review permissions' })
  await waitFor(() => expect(install).toBeEnabled())
  expect(
    within(
      screen.getByRole('region', { name: 'Connection settings' })
    ).getByText('https://old.example.com')
  ).toBeVisible()
  await user.click(install)
  await confirmPermissions(user)
  expect(api.activateTaskPlugin).not.toHaveBeenCalled()
  expect(api.installMarketplacePlugin).toHaveBeenCalledWith({
    source: 'const old = 0',
    sourceSha256: createHash('sha256').update('const old = 0').digest('hex'),
    key: 'demo',
    kind: 'task',
    version: '1.0',
    confirmed: true,
    remark: 'Official v1.0',
    icon: undefined,
  })
})

test('a single published version remains visible and cannot be changed', () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(() => new Promise(() => {}))
  )
  renderDialog()
  expect(
    screen.getByRole('combobox', { name: 'Select version' })
  ).toBeDisabled()
  expect(screen.getByRole('combobox', { name: 'Select version' })).toHaveValue(
    '1.1 · Latest version'
  )
})

test.each(['0.9', '1.1', '1.0'])(
  'installing 1.0 from active %s shows the target diff and leaves the saved version disabled',
  async (installedVersion) => {
    const user = userEvent.setup()
    vi.stubGlobal('crypto', webcrypto)
    vi.stubGlobal(
      'fetch',
      vi.fn(
        async (url: string) =>
          new Response(url.endsWith('old.js') ? 'const old = 0' : source)
      )
    )
    api.getTaskPlugin.mockResolvedValue({
      meta: { version: installedVersion },
      source: 'const current = 1',
    })
    api.installMarketplacePlugin.mockResolvedValue({
      meta: { key: 'demo', name: 'Demo', version: '1.0' },
      plugin: { active: false },
    })
    let finishInstall!: () => void
    api.installMarketplacePlugin.mockImplementation(
      () =>
        new Promise((resolve) => {
          finishInstall = () =>
            resolve({ key: 'demo', version: '1.0', kind: 'task' })
        })
    )
    const { onOpenChange } = renderDialog(
      true,
      undefined,
      true,
      installedVersion
    )
    const selector = screen.getByRole('combobox', { name: 'Select version' })
    await user.click(selector)
    await user.click(
      screen.getByRole('option', {
        name: installedVersion === '1.0' ? '1.0 · Active version' : '1.0',
      })
    )
    if (installedVersion === '1.0') {
      await user.click(screen.getByRole('tab', { name: 'Version differences' }))
    }
    expect(await screen.findByText('+ const old = 0')).toBeVisible()
    expect(
      screen.getByText(`Current v${installedVersion} → install v1.0`)
    ).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Review permissions' }))
    await confirmPermissions(user)
    await waitFor(() =>
      expect(api.installMarketplacePlugin).toHaveBeenCalledWith(
        expect.objectContaining({ version: '1.0', confirmed: true })
      )
    )
    expect(selector).toBeDisabled()
    expect(onOpenChange).not.toHaveBeenCalled()
    await act(async () => finishInstall())
    expect(api.activateTaskPlugin).not.toHaveBeenCalled()
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
  }
)

test('a late response for the previous version cannot replace the selected source', async () => {
  const user = userEvent.setup()
  vi.stubGlobal('crypto', webcrypto)
  let finishLatest!: (value: Response) => void
  vi.stubGlobal(
    'fetch',
    vi.fn((url: string) =>
      url.endsWith('old.js')
        ? Promise.resolve(new Response('const old = 0'))
        : new Promise<Response>((resolve) => {
            finishLatest = resolve
          })
    )
  )
  api.installMarketplacePlugin.mockResolvedValue({
    meta: { name: 'Demo', version: '1.0' },
    plugin: { active: true },
  })
  const { reopen } = renderDialog(false, undefined, true)
  const selector = screen.getByRole('combobox', { name: 'Select version' })
  await user.click(selector)
  await user.keyboard('1.0{ArrowDown}{Enter}')
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Review permissions' })
    ).toBeEnabled()
  )
  await act(async () => finishLatest(new Response(source)))
  expect(selector).toHaveValue('1.0')
  await user.click(screen.getByRole('button', { name: 'Review permissions' }))
  await confirmPermissions(user)
  expect(api.installMarketplacePlugin).toHaveBeenCalledWith(
    expect.objectContaining({
      source: 'const old = 0',
      version: '1.0',
    })
  )
  reopen()
  expect(screen.getByRole('combobox', { name: 'Select version' })).toHaveValue(
    '1.1 · Latest version'
  )
})

test.each(['download', 'hash'])(
  'switching versions blocks installation on %s failure',
  async (failure) => {
    const user = userEvent.setup()
    vi.stubGlobal('crypto', webcrypto)
    let finishOld!: (value: Response) => void
    vi.stubGlobal(
      'fetch',
      vi.fn((url: string) =>
        url.endsWith('old.js')
          ? new Promise<Response>((resolve) => {
              finishOld = resolve
            })
          : Promise.resolve(new Response(source))
      )
    )
    renderDialog(false, undefined, true)
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Review permissions' })
      ).toBeEnabled()
    )
    await user.click(screen.getByRole('combobox', { name: 'Select version' }))
    await user.click(screen.getByRole('option', { name: '1.0' }))
    expect(
      screen.getByRole('button', { name: 'Review permissions' })
    ).toBeDisabled()
    await act(async () =>
      finishOld(
        new Response('wrong source', {
          status: failure === 'download' ? 500 : 200,
        })
      )
    )
    if (failure === 'hash') {
      expect(await screen.findByText('Integrity check failed')).toBeVisible()
    } else {
      expect(
        await screen.findByText(/Could not fetch the plugin source/)
      ).toBeVisible()
    }
    expect(
      screen.getByRole('button', { name: 'Review permissions' })
    ).toBeDisabled()
  }
)

test('installation failure stays open and changing version clears the installation error', async () => {
  const user = userEvent.setup()
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(source))
  )
  api.installMarketplacePlugin.mockResolvedValue({
    meta: { key: 'demo', name: 'Demo', version: '1.1' },
    plugin: { active: false },
  })
  api.installMarketplacePlugin.mockRejectedValue(
    new Error('installation rejected')
  )
  const { onOpenChange } = renderDialog(false, undefined, true)
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Review permissions' })
    ).toBeEnabled()
  )
  await user.click(screen.getByRole('button', { name: 'Review permissions' }))
  await confirmPermissions(user)
  expect(await screen.findByText('installation rejected')).toBeVisible()
  expect(onOpenChange).not.toHaveBeenCalled()
  await user.click(screen.getByRole('combobox', { name: 'Select version' }))
  await user.click(screen.getByRole('option', { name: '1.0' }))
  expect(screen.queryByText('installation rejected')).not.toBeInTheDocument()
})

test('details come first and only choosing a different installed version opens differences', async () => {
  const user = userEvent.setup()
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(source))
  )
  api.getTaskPlugin.mockResolvedValue({ meta: { version: '1.0' }, source })
  renderDialog(true, undefined, true)
  const details = screen.getByRole('tab', { name: 'Plugin details' })
  const diff = screen.getByRole('tab', { name: 'Version differences' })
  expect(screen.getAllByRole('tab')[0]).toBe(details)
  expect(details).toHaveAttribute('aria-selected', 'true')
  await user.click(screen.getByRole('combobox', { name: 'Select version' }))
  await user.click(screen.getByRole('option', { name: '1.0 · Active version' }))
  expect(details).toHaveAttribute('aria-selected', 'true')
  await user.click(screen.getByRole('combobox', { name: 'Select version' }))
  await user.click(screen.getByRole('option', { name: '1.1 · Latest version' }))
  expect(diff).toHaveAttribute('aria-selected', 'true')
  expect(await screen.findByText('No source changes')).toBeVisible()
  expect(
    screen.queryByRole('region', { name: 'Supported interfaces' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('combobox', { name: 'Select version' }))
  await user.click(screen.getByRole('option', { name: '1.0 · Active version' }))
  expect(details).toHaveAttribute('aria-selected', 'true')
})

test('first installation opens plugin details and offers full source without a differences tab', () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(() => new Promise(() => {}))
  )
  renderDialog()
  expect(screen.getByRole('tab', { name: 'Plugin details' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  expect(screen.getByRole('tab', { name: 'Full source' })).toBeVisible()
  expect(
    screen.queryByRole('tab', { name: 'Version differences' })
  ).not.toBeInTheDocument()
})

test('a factory plugin uses its built-in source as the diff baseline and installs the selected override', async () => {
  const user = userEvent.setup()
  vi.stubGlobal('crypto', webcrypto)
  vi.stubGlobal(
    'fetch',
    vi.fn(
      async (url: string) =>
        new Response(url.endsWith('old.js') ? 'const old = 0' : source)
    )
  )
  api.getTaskPlugin.mockResolvedValue({
    layer: 'factory',
    meta: { version: '1.1' },
    source: 'const factory = 1',
  })
  api.installMarketplacePlugin.mockResolvedValue({
    layer: 'override',
    meta: { key: 'demo', name: 'Demo', version: '1.0' },
    plugin: { active: true },
  })
  const { client, onOpenChange } = renderDialog(true, undefined, true, '1.1')
  const installed = [
    { meta: { key: 'demo', version: '1.1' }, source: 'factory' },
  ]
  const updated = [
    { meta: { key: 'demo', version: '1.0' }, source: 'override_over_factory' },
  ]
  client.setQueryData(['task-plugins'], installed)
  const observer = new QueryObserver(client, {
    queryKey: ['task-plugins'],
    queryFn: async () => updated,
    staleTime: Infinity,
  })
  const unsubscribe = observer.subscribe(() => {})
  expect(screen.getByRole('tab', { name: 'Plugin details' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  await user.click(screen.getByRole('combobox', { name: 'Select version' }))
  await user.click(screen.getByRole('option', { name: '1.0' }))
  expect(await screen.findByText('- const factory = 1')).toBeVisible()
  expect(screen.getByText('+ const old = 0')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Review permissions' }))
  await confirmPermissions(user)
  expect(api.installMarketplacePlugin).toHaveBeenCalledWith({
    source: 'const old = 0',
    sourceSha256: createHash('sha256').update('const old = 0').digest('hex'),
    key: 'demo',
    kind: 'task',
    version: '1.0',
    confirmed: true,
    remark: 'Official v1.0',
    icon: undefined,
  })
  await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
  await waitFor(() => expect(observer.getCurrentResult().data).toEqual(updated))
  unsubscribe()
})

test('changelog is fetched only after opening its tab and a missing log does not block installation', async () => {
  const user = userEvent.setup()
  const fetchMock = vi.fn(async (url: string) => {
    if (url.endsWith('CHANGELOG.md')) return new Response(null, { status: 404 })
    return new Response(source)
  })
  vi.stubGlobal('fetch', fetchMock)
  renderDialog()
  const install = screen.getByRole('button', { name: 'Review permissions' })
  await waitFor(() => expect(install).toBeEnabled())
  expect(
    fetchMock.mock.calls.some(([url]) => url.endsWith('CHANGELOG.md'))
  ).toBe(false)
  const changelog = screen.getByRole('tab', { name: 'Changelog' })
  changelog.focus()
  await user.keyboard('{Enter}')
  expect(changelog).toHaveAttribute('aria-selected', 'true')
  expect(
    await screen.findByText('No changelog for this version.')
  ).toBeVisible()
  expect(install).toBeEnabled()
  expect(api.installMarketplacePlugin).not.toHaveBeenCalled()
})

test('changing the selected version while reading changelog keeps that tab open', async () => {
  const user = userEvent.setup()
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      if (url.endsWith('CHANGELOG.md')) {
        return new Response(null, { status: 404 })
      }
      return new Response(source)
    })
  )
  api.getTaskPlugin.mockResolvedValue({ meta: { version: '1.0' }, source })
  renderDialog(true, undefined, true)
  const changelog = screen.getByRole('tab', { name: 'Changelog' })
  await user.click(changelog)
  expect(
    await screen.findByText('No changelog for this version.')
  ).toBeVisible()
  await user.click(screen.getByRole('combobox', { name: 'Select version' }))
  await user.click(screen.getByRole('option', { name: '1.0 · Active version' }))
  expect(changelog).toHaveAttribute('aria-selected', 'true')
  await waitFor(() =>
    expect(screen.getByText('Could not load the changelog')).toBeVisible()
  )
})
