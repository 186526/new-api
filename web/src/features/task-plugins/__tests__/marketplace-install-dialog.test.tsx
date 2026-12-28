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

import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import {
  api,
  source,
  renderDialog,
  renderMarketplace,
  confirmPermissions,
} from './marketplace-dialog-fixture'

test.each(['provider', 'request'])(
  'pins %s release independently of a task using the same key',
  async (kind) => {
    const user = userEvent.setup()
    const sha256 = createHash('sha256').update(source).digest('hex')
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response(source))
    )
    api.installMarketplacePlugin.mockResolvedValue({
      key: 'demo',
      kind,
      version: '1.1',
    })
    renderMarketplace({ upgrade: true, sha256, kind })
    const review = screen.getByRole('button', { name: 'Review permissions' })
    await waitFor(() => expect(review).toBeEnabled())
    expect(api.getTaskPlugin).not.toHaveBeenCalled()
    expect(
      screen.queryByRole('tab', { name: 'Version differences' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText(/Current v1.0/)).not.toBeInTheDocument()
    await user.click(review)
    await confirmPermissions(user)
    await waitFor(() =>
      expect(api.installMarketplacePlugin).toHaveBeenCalledWith(
        expect.objectContaining({
          sourceSha256: sha256,
          kind,
          version: '1.1',
          confirmed: true,
        })
      )
    )
  }
)

test('a missing index hash cannot authorize an install', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(source))
  )
  renderDialog(false, '')
  await waitFor(() =>
    expect(
      screen.queryByText('Fetching plugin source...')
    ).not.toBeInTheDocument()
  )
  expect(screen.getByText('No integrity hash')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Review permissions' })
  ).toBeDisabled()
})
test('loading keeps installation disabled and footer outside the bounded scroll body', () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(() => new Promise(() => {}))
  )
  renderDialog()
  const dialog = screen.getByRole('dialog')
  expect(dialog).toHaveClass(
    'sm:max-w-3xl',
    'max-h-[var(--dialog-available-height,calc(100dvh-2rem))]',
    'overflow-y-auto'
  )
  const footer = dialog.querySelector('[data-slot=dialog-footer]')
  const body = [...dialog.children].find((element) =>
    element.classList.contains('overflow-y-auto')
  )
  expect(body).toBeDefined()
  if (!body || !footer) throw new Error('Missing dialog scroll body or footer')
  expect(body.contains(footer)).toBe(false)
  expect(
    screen.getByRole('button', { name: 'Review permissions' })
  ).toBeDisabled()
  expect(screen.getByText('Fetching plugin source...')).toBeInTheDocument()
})
test('download failure shows the error and prevents installation', async () => {
  vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('offline')))
  renderDialog()
  expect(
    await screen.findByText(/Could not fetch the plugin source/)
  ).toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Review permissions' })
  ).toBeDisabled()
})
test('hash mismatch blocks installation and the complete hash can be copied', async () => {
  const user = userEvent.setup()
  vi.stubGlobal('crypto', webcrypto)
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(source))
  )
  const hash = 'a'.repeat(64)
  renderDialog(false, hash)
  expect(await screen.findByText('Integrity check failed')).toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Review permissions' })
  ).toBeDisabled()
  expect(screen.queryByText(hash)).not.toBeInTheDocument()
  const details = screen.getByRole('button', { name: 'Integrity hash' })
  expect(details).toHaveAttribute('aria-expanded', 'false')
  details.focus()
  await user.keyboard('{Enter}')
  expect(details).toHaveAttribute('aria-expanded', 'true')
  expect(screen.getByText(hash)).toHaveClass('break-all')
  await user.click(screen.getByRole('button', { name: 'Copy to clipboard' }))
  expect(await navigator.clipboard.readText()).toBe(hash)
})
test('first install shows source on demand and disables repeat submission until success', async () => {
  const user = userEvent.setup()
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(source))
  )
  let resolveInstall!: (value: unknown) => void
  api.installMarketplacePlugin.mockImplementation(
    () =>
      new Promise((resolve) => {
        resolveInstall = resolve
      })
  )
  const { onOpenChange } = renderDialog()
  await user.click(screen.getByRole('tab', { name: 'Full source' }))
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Review permissions' })
    ).toBeEnabled()
  )
  expect(screen.getByRole('textbox', { name: 'Plugin source' })).toHaveValue(
    source
  )
  await user.click(screen.getByRole('button', { name: 'Review permissions' }))
  await confirmPermissions(user)
  expect(
    await screen.findByRole('button', { name: 'Installing...' })
  ).toBeDisabled()
  expect(api.installMarketplacePlugin).toHaveBeenCalledWith({
    source,
    sourceSha256: createHash('sha256').update(source).digest('hex'),
    key: 'demo',
    kind: 'task',
    version: '1.1',
    confirmed: true,
    remark: 'Official v1.1',
    icon: undefined,
  })
  resolveInstall({ key: 'demo', kind: 'task', version: '1.1' })
  await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false))
})
test('installed plugins allow opening differences and switching to full source with the keyboard', async () => {
  const user = userEvent.setup()
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(source))
  )
  api.getTaskPlugin.mockResolvedValue({
    meta: { version: '1.0' },
    source: 'const old = 0',
  })
  renderDialog(true)
  const diffTab = await screen.findByRole('tab', {
    name: 'Version differences',
  })
  await user.click(diffTab)
  expect(diffTab).toHaveAttribute('aria-selected', 'true')
  expect(await screen.findByText('- const old = 0')).toBeInTheDocument()
  diffTab.focus()
  await user.keyboard('{ArrowRight}{Enter}')
  expect(screen.getByRole('tab', { name: 'Full source' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  expect(
    screen.getByRole('button', { name: 'Review permissions' })
  ).toBeEnabled()
})

const metaSource = `export const meta = {
  models: ['incho_music', 'voice', 'instrumental', 'remix', 'ambient', 'lyrics', 'extended'],
  baseUrl: 'https://open.yinchaoyongxian.com',
  protocols: [{name: 'openai_responses', supports: ['stream', 'sync', 'background'], models: ['incho_music']}],
  routes: [
    {method: 'POST', path: '/incho/submit/:action', type: 'submit'},
    {method: 'GET', path: '/incho/fetch/:task_id', type: 'query'},
  ],
};`

test('shows all four Incho interfaces and explains absent authentication and extra domains', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(metaSource))
  )
  renderDialog()
  const endpoints = screen.getByRole('region', { name: 'Supported interfaces' })
  expect(
    await within(endpoints).findByText('/incho/submit/:action')
  ).toBeVisible()
  expect(within(endpoints).getByText('/incho/fetch/:task_id')).toBeVisible()
  const create = within(endpoints).getByText('/v1/responses').closest('li')
  const query = within(endpoints)
    .getByText('/v1/responses/{response_id}')
    .closest('li')
  if (!create || !query) throw new Error('Missing protocol endpoints')
  expect(within(create).getByText('POST')).toBeVisible()
  expect(within(create).getByText('stream')).toBeVisible()
  expect(within(create).getByText('sync')).toBeVisible()
  expect(within(create).getByText('background')).toBeVisible()
  expect(within(query).queryByText('stream')).not.toBeInTheDocument()
  const connections = screen.getByRole('region', {
    name: 'Connection settings',
  })
  expect(
    within(connections).getByText('No extra domains declared')
  ).toBeVisible()
  expect(
    within(connections).getByText(
      'Not declared; an API key may still be required.'
    )
  ).toBeVisible()
  expect(
    within(connections).queryByText('From marketplace index')
  ).not.toBeInTheDocument()
  expect(
    screen.queryByText('Some plugin information could not be read')
  ).not.toBeInTheDocument()
})

test('keyboard users can expand the full model list and inspect a protocol model scope', async () => {
  const user = userEvent.setup()
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(metaSource))
  )
  renderDialog()
  const more = await screen.findByRole('button', { name: 'More models (1)' })
  const models = screen.getByRole('region', { name: 'Supported models' })
  expect(within(models).queryByText('extended')).not.toBeInTheDocument()
  more.focus()
  await user.keyboard('{Enter}')
  expect(more).toHaveAttribute('aria-expanded', 'true')
  expect(within(models).getByText('extended')).toBeVisible()
  const scope = screen.getByRole('button', { name: 'Model scope' })
  scope.focus()
  await user.keyboard('{Enter}')
  expect(scope).toHaveAttribute('aria-expanded', 'true')
  const scopePanel = screen.getByRole('dialog', { name: 'Model scope' })
  expect(within(scopePanel).getByText('incho_music')).toBeVisible()
})

test('model constants show source models without an unreadable metadata warning', async () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(
      async () =>
        new Response(`
      const MODELS = ['jev-1.13.0', 'jev-latest', 'jev-preview'];
      export const meta = {models: MODELS};
      function validate(model) { return MODELS.includes(model); }
    `)
    )
  )
  renderDialog()
  const models = screen.getByRole('region', { name: 'Supported models' })
  expect(await within(models).findByText('jev-1.13.0')).toBeVisible()
  expect(within(models).getByText('jev-latest')).toBeVisible()
  expect(within(models).getByText('jev-preview')).toBeVisible()
  expect(
    within(models).queryByText('From marketplace index')
  ).not.toBeInTheDocument()
  expect(
    screen.queryByText('Some plugin information could not be read')
  ).not.toBeInTheDocument()
})

test('unreadable metadata can be retried while a mismatched hash prevents installation', async () => {
  const user = userEvent.setup()
  vi.stubGlobal(
    'fetch',
    vi
      .fn()
      .mockResolvedValueOnce(new Response('export const meta = makeMeta();'))
      .mockResolvedValueOnce(new Response(metaSource))
  )
  renderDialog()
  expect(
    await screen.findByText('Some plugin information could not be read')
  ).toBeVisible()
  expect(
    screen.queryByText('No extra domains declared')
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Review permissions' })
  ).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  await waitFor(() =>
    expect(
      screen.queryByText('Some plugin information could not be read')
    ).not.toBeInTheDocument()
  )
  expect(
    within(
      screen.getByRole('region', { name: 'Supported interfaces' })
    ).getByText('/incho/submit/:action')
  ).toBeVisible()
})

test('a matching hash shows verification separately from code safety and keeps hash details collapsed', async () => {
  vi.stubGlobal('crypto', webcrypto)
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(metaSource))
  )
  const hash = createHash('sha256').update(metaSource).digest('hex')
  renderDialog(false, hash)
  expect(await screen.findByText('File integrity verified')).toBeVisible()
  expect(
    screen.getByText(
      'A matching hash confirms the published file, not the safety of its code.'
    )
  ).toBeVisible()
  expect(screen.queryByText(hash)).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Review permissions' })
  ).toBeEnabled()
})

test('a browser without WebCrypto reports that verification is unavailable instead of claiming success', async () => {
  vi.stubGlobal('crypto', {})
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(metaSource))
  )
  renderDialog(false, 'a'.repeat(64))
  expect(
    await screen.findByText(
      'Integrity verification unavailable in this environment'
    )
  ).toBeVisible()
  expect(screen.queryByText('File integrity verified')).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Review permissions' })
  ).toBeDisabled()
})
