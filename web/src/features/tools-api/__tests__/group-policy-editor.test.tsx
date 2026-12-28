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
import { toast } from 'sonner'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  policiesPath,
  version,
  toolsSearch,
  toolsFetch,
  renderToolsApi,
  mockOptions,
} from './group-policy-editor-fixture'

function getRuleMode(endpoint: string, mode: string) {
  return within(screen.getByRole('group', { name: endpoint })).getByRole(
    'button',
    { name: mode }
  )
}

test('selecting another configured group displays its independent rules', async () => {
  mockOptions(
    JSON.stringify({ premium: { 'tools/search': { mode: 'disabled' } } })
  )
  renderToolsApi()
  const user = userEvent.setup()
  const group = await screen.findByRole('combobox', { name: 'Group' })
  await user.click(
    screen.getByRole('button', { name: /Per-protocol overrides \(Advanced\)/ })
  )

  expect(getRuleMode(toolsSearch, 'toolsApi.inherit')).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  await user.selectOptions(group, 'premium')
  expect(getRuleMode(toolsSearch, 'Disabled')).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  expect(getRuleMode(toolsFetch, 'toolsApi.inherit')).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  expect(group).toHaveFocus()
})

test('inherited Fetch explains the built-in rank separately from channel-free fallback', async () => {
  mockOptions('{}')
  renderToolsApi()
  await screen.findByRole('combobox', { name: 'Group' })

  const fetchMode = screen.getByRole('group', { name: 'Fetch' })
  expect(fetchMode).toHaveAccessibleDescription(
    /configured global routing defaults.*eligible channel providers first, then Local Fetch, then global Exa when its key is configured/i
  )
  expect(
    screen.getByText(/channel-free fallback is off by default/i)
  ).toHaveTextContent(
    /no eligible channel.*group policy.*Alpha Search is excluded/i
  )
})

test.each([
  ['toolsApi.prefer', /unlisted eligible providers can still be used/i],
  ['Only listed providers', /listing a provider does not make it eligible/i],
  ['Disabled', /blocks requests to these endpoints for this group/i],
])(
  'selecting Fetch mode %s updates the live help without saving',
  async (mode, guidance) => {
    mockOptions('{}')
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    renderToolsApi()
    await screen.findByRole('combobox', { name: 'Group' })
    const fetchMode = screen.getByRole('group', { name: 'Fetch' })
    const button = within(fetchMode).getByRole('button', { name: mode })
    const user = userEvent.setup()

    button.focus()
    await user.keyboard('[Space]')

    expect(button).toHaveFocus()
    expect(button).toHaveAttribute('aria-pressed', 'true')
    expect(fetchMode).toHaveAccessibleDescription(guidance)
    expect(screen.getByText(guidance)).toHaveAttribute('role', 'status')
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled()
    expect(put).not.toHaveBeenCalled()
  }
)

test('mixed Fetch rules refer to per-protocol overrides instead of a shared default', async () => {
  mockOptions(
    JSON.stringify({ default: { 'tools/fetch': { mode: 'disabled' } } })
  )
  renderToolsApi()
  await screen.findByRole('combobox', { name: 'Group' })

  const fetchMode = screen.getByRole('group', { name: 'Fetch' })
  expect(fetchMode).toHaveAccessibleDescription(
    /protocols use different rules/i
  )
  expect(within(fetchMode).queryByRole('button', { pressed: true })).toBeNull()
  expect(
    screen.getByRole('button', { name: /Per-protocol overrides \(Advanced\)/ })
  ).toHaveAttribute('aria-expanded', 'true')
})

test('saving inherit removes only the edited override', async () => {
  mockOptions(
    JSON.stringify({
      default: {
        'tools/search': { mode: 'disabled' },
        'moonshot/fetch': { mode: 'prefer', providers: ['local'] },
      },
    })
  )
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderToolsApi()
  await screen.findByRole('combobox', { name: 'Group' })
  const user = userEvent.setup()
  await user.click(getRuleMode(toolsSearch, 'toolsApi.inherit'))
  await user.click(screen.getByRole('button', { name: 'Save changes' }))

  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(policiesPath, {
      version,
      value: JSON.stringify({
        default: { 'moonshot/fetch': { mode: 'prefer', providers: ['local'] } },
      }),
    })
  )
})

test('saving custom provider priority writes the latest rules and refreshes options', async () => {
  let stored = JSON.stringify({
    default: { 'alpha/search': { mode: 'disabled' } },
  })
  const get = vi.spyOn(api, 'get').mockImplementation(async (path) => ({
    data: {
      success: true,
      data:
        path === '/api/group/'
          ? ['default', 'premium']
          : { version, value: stored },
    },
  }))
  const put = vi.spyOn(api, 'put').mockImplementation(async (_path, body) => {
    if (
      !body ||
      typeof body !== 'object' ||
      !('value' in body) ||
      typeof body.value !== 'string'
    ) {
      throw new Error('Expected a string-valued option')
    }
    stored = body.value
    return {
      data: { success: true, data: { value: stored, version: 'saved' } },
    }
  })
  renderToolsApi()
  await screen.findByRole('combobox', { name: 'Group' })
  const user = userEvent.setup()
  await user.click(getRuleMode(toolsSearch, 'toolsApi.prefer'))
  const order = screen.getByRole('combobox', {
    name: `Provider order ${toolsSearch}`,
  })
  expect(
    within(order).queryByRole('option', { name: 'local' })
  ).not.toBeInTheDocument()
  await user.selectOptions(order, 'deepseek')
  await user.selectOptions(order, 'exa')
  await user.click(screen.getByRole('button', { name: 'Move up: exa' }))
  // Another administrator changed a different rule and group after the form loaded.
  stored = JSON.stringify({
    default: { 'alpha/search': { mode: 'prefer', providers: ['codex'] } },
    premium: { 'moonshot/fetch': { mode: 'disabled' } },
  })
  await user.click(screen.getByRole('button', { name: 'Save changes' }))

  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  )
  expect(put).toHaveBeenCalledWith(policiesPath, {
    version,
    value: stored,
  })
  expect(JSON.parse(stored)).toEqual({
    default: {
      'alpha/search': { mode: 'prefer', providers: ['codex'] },
      'tools/search': { mode: 'prefer', providers: ['exa', 'deepseek'] },
    },
    premium: { 'moonshot/fetch': { mode: 'disabled' } },
  })
  expect(get.mock.calls.filter(([path]) => path === policiesPath)).toHaveLength(
    2
  )
})

test('submitting an empty allowlist focuses the invalid field without writing options', async () => {
  mockOptions('{}')
  const put = vi.spyOn(api, 'put')
  renderToolsApi()
  await screen.findByRole('combobox', { name: 'Group' })
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: /Per-protocol overrides \(Advanced\)/ })
  )
  const only = getRuleMode(toolsSearch, 'Only listed providers')
  only.focus()
  await user.keyboard('[Space]')
  expect(only).toHaveAttribute('aria-pressed', 'true')
  const order = screen.getByRole('combobox', {
    name: `Provider order ${toolsSearch}`,
  })
  await user.click(screen.getByRole('button', { name: 'Save changes' }))

  expect(await screen.findByText('toolsApi.providerRequired')).toBeVisible()
  expect(order).toHaveAttribute('aria-invalid', 'true')
  expect(order).toHaveFocus()
  expect(put).not.toHaveBeenCalled()
})

test('rejected saves show the server message and keep the edited rules', async () => {
  mockOptions('{}')
  vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: false, message: 'Rejected rule' },
  })
  const errorToast = vi.spyOn(toast, 'error')
  renderToolsApi()
  const group = await screen.findByRole('combobox', { name: 'Group' })
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: /Per-protocol overrides \(Advanced\)/ })
  )
  const disabled = getRuleMode(toolsSearch, 'Disabled')
  await user.click(disabled)
  await user.click(screen.getByRole('button', { name: 'Save changes' }))

  await waitFor(() => expect(errorToast).toHaveBeenCalledWith('Rejected rule'))
  expect(disabled).toHaveAttribute('aria-pressed', 'true')
  expect(group).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Discard changes' }))
  expect(group).toBeEnabled()
})

test('copying a group preserves the strict allowlist mode and provider order', async () => {
  const rule = { mode: 'only', providers: ['codex', 'deepseek'] }
  const premium = { 'tools/search': rule }
  mockOptions(JSON.stringify({ premium }))
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderToolsApi()
  const copyGroup = await screen.findByRole('combobox', {
    name: 'Copy rules from group',
  })
  const user = userEvent.setup()
  await user.selectOptions(copyGroup, 'premium')
  expect(getRuleMode(toolsSearch, 'Only listed providers')).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(policiesPath, {
      version,
      value: JSON.stringify({ premium, default: { 'tools/search': rule } }),
    })
  )
})

test('invalid stored rules show the read error and never offer a destructive replacement', async () => {
  mockOptions('{invalid')
  renderToolsApi()

  expect(await screen.findByText('toolsApi.invalidRules')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Save changes' })
  ).not.toBeInTheDocument()
})

test('an empty group response offers no rule editor', async () => {
  mockOptions('{}', [])
  renderToolsApi()

  expect(await screen.findByText('toolsApi.noGroups')).toBeVisible()
  expect(
    screen.queryByRole('combobox', { name: 'Group' })
  ).not.toBeInTheDocument()
})

test('an unavailable directory preserves a saved provider outside the fallback catalog', async () => {
  mockOptions(
    JSON.stringify({
      default: {
        'tools/search': { mode: 'only', providers: ['new-provider'] },
      },
    })
  )
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true, data: { value: '{}', version: 'saved' } },
  })
  renderToolsApi()
  const user = userEvent.setup()
  expect(
    await screen.findByText(
      'Provider directory is unavailable. Existing selections are preserved.'
    )
  ).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Remove: new-provider' })
  ).toBeVisible()
  await user.click(getRuleMode(toolsFetch, 'Disabled'))
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(policiesPath, {
      version,
      value: JSON.stringify({
        default: {
          'tools/search': { mode: 'only', providers: ['new-provider'] },
          'tools/fetch': { mode: 'disabled' },
        },
      }),
    })
  )
})

test('a version conflict preserves the draft and does not retry the write', async () => {
  mockOptions('{}')
  const put = vi.spyOn(api, 'put').mockRejectedValue({
    isAxiosError: true,
    response: { status: 409, data: { data: { value: '{}', version: 'new' } } },
  })
  renderToolsApi()
  await screen.findByRole('combobox', { name: 'Group' })
  const user = userEvent.setup()
  await user.click(
    screen.getByRole('button', { name: /Per-protocol overrides \(Advanced\)/ })
  )
  await user.click(getRuleMode(toolsSearch, 'Disabled'))
  await user.click(screen.getByRole('button', { name: 'Save changes' }))
  const review = await screen.findByRole('button', { name: 'Keep draft' })
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  expect(getRuleMode(toolsSearch, 'Disabled')).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  await user.click(review)
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled()
  expect(put).toHaveBeenCalledTimes(1)
})

test('orphan cleanup confirms and saves only the absent groups using CAS', async () => {
  const keep = { 'tools/search': { mode: 'disabled' } }
  mockOptions(JSON.stringify({ retired: keep, default: keep }))
  const put = vi.spyOn(api, 'put').mockResolvedValue({
    data: {
      success: true,
      data: { version: 'new', value: JSON.stringify({ default: keep }) },
    },
  })
  renderToolsApi()
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', { name: /Remove orphan policies/ })
  )
  const dialog = screen.getByRole('alertdialog')
  expect(within(dialog).getByText('retired')).toBeVisible()
  expect(put).not.toHaveBeenCalled()
  await user.click(
    within(dialog).getByRole('button', { name: 'Remove policies' })
  )
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(policiesPath, {
      version,
      value: JSON.stringify({ default: keep }),
    })
  )
})
