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
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { gatewayExample, gatewayOption } from '../gateway-policy'
import { options, policy, show } from './routing-fixture'

it('validates the gateway policy and patches only its JSON option', async () => {
  policy.options[gatewayOption] = '{"sample_percent":15}'
  show()
  const editor = await screen.findByRole('textbox', {
    name: 'Gateway policy JSON',
  })
  expect(editor).toHaveValue(JSON.stringify({ sample_percent: 15 }, null, 2))
  const save = screen.getByRole('button', { name: 'Save Changes' })
  fireEvent.input(editor, { target: { value: '{"sample_percent":101}' } })
  await userEvent.click(save)
  expect(
    await screen.findByText('Check the gateway policy field sample_percent.')
  ).toBeVisible()
  expect(api.patch).not.toHaveBeenCalled()
  const value = JSON.stringify(gatewayExample)
  fireEvent.input(editor, { target: { value } })
  await userEvent.click(save)
  await waitFor(() =>
    expect(api.patch).toHaveBeenCalledWith('/api/option/request_policy', {
      options: { [gatewayOption]: value },
    })
  )
})

it('opens global affinity settings and the complete rules table without switching views', async () => {
  show()
  expect(await screen.findByRole('table')).toBeVisible()
  expect(
    screen.getByRole('radio', {
      name: 'Prefer the original channel, allow switching',
    })
  ).toBeChecked()
  expect(
    screen.getByRole('radio', { name: 'Do not keep sessions' })
  ).toBeVisible()
  expect(
    screen.getByRole('radio', {
      name: 'Prefer the original channel, allow switching',
    })
  ).toBeVisible()
  expect(
    screen.getByRole('radio', {
      name: 'Prefer the original channel, allow switching',
    })
  ).toHaveAccessibleDescription('Reduces cache hit rate')
  expect(
    screen.getByRole('radio', { name: 'Require the original channel' })
  ).toBeVisible()
  expect(
    screen.getByRole('spinbutton', {
      name: 'Maximum retries',
    })
  ).toBeVisible()
  expect(
    screen.queryByRole('switch', { name: 'Switch affinity on success' })
  ).not.toBeInTheDocument()
  await userEvent.click(
    screen.getByRole('button', { name: 'Affinity cache settings' })
  )
  expect(
    screen.getByRole('spinbutton', { name: 'Maximum cached sessions' })
  ).toBeVisible()
  expect(
    screen.getByRole('spinbutton', {
      name: 'Default session lifetime (seconds)',
    })
  ).toBeVisible()
  expect(
    screen.getByRole('switch', {
      name: 'Update the session binding after a successful switch',
    })
  ).toBeVisible()
  expect(
    screen.getByRole('switch', {
      name: 'Keep the session binding when the channel is unavailable',
    })
  ).toBeVisible()
  expect(screen.getAllByRole('button', { name: 'Save Changes' })).toHaveLength(
    1
  )
  expect(
    screen.queryByRole('button', { name: 'Manage all session rules' })
  ).not.toBeInTheDocument()
})
it('session rules sit between the session defaults and the retry budget', async () => {
  show()
  const table = await screen.findByRole('table')
  const defaults = screen.getByRole('switch', {
    name: 'Enable session affinity',
  })
  const retries = screen.getByRole('spinbutton', { name: 'Maximum retries' })
  const follows = (first: Element, second: Element) =>
    Boolean(
      first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING
    )
  expect(follows(defaults, table)).toBe(true)
  expect(follows(table, retries)).toBe(true)
  expect(
    screen.queryByRole('complementary', { name: 'Policy preview' })
  ).not.toBeInTheDocument()
})
it('editing a rule and retries saves one draft without dropping transforms or extension fields', async () => {
  show()
  const retries = await screen.findByRole('spinbutton', {
    name: 'Maximum retries',
  })
  fireEvent.change(retries, { target: { value: '5' } })
  await userEvent.click(screen.getByRole('button', { name: 'Edit Rule' }))
  const dialog = screen.getByRole('dialog')
  const behavior = within(dialog).getByRole('combobox', {
    name: 'Session behavior',
  })
  expect(behavior).toHaveValue('prefer')
  await userEvent.selectOptions(behavior, 'strict')
  fireEvent.change(within(dialog).getByRole('textbox', { name: /^Name/ }), {
    target: { value: 'Renamed session' },
  })
  await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  expect(api.patch).not.toHaveBeenCalled()
  expect(screen.getByRole('table')).toHaveTextContent('Renamed session')
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(1))
  const payload = vi.mocked(api.patch).mock.calls[0][1] as {
    options: Record<string, string>
  }
  expect(payload.options.RetryTimes).toBe('5')
  expect(Object.keys(payload.options)).toEqual([
    'RetryTimes',
    'channel_affinity_setting.rules',
  ])
  expect(
    JSON.parse(payload.options['channel_affinity_setting.rules'])[0]
  ).toMatchObject({
    name: 'Renamed session',
    session_mode: 'strict',
    skip_retry_on_failure: false,
    include_using_group: false,
    param_override_template: { temperature: 0 },
    future_field: { retained: true },
  })
})

it('keeps binding options available for rule overrides regardless of the global default', async () => {
  show()
  const children = await screen.findByRole('group', {
    name: 'Channel switching options',
  })
  const update = within(children).getByRole('switch', {
    name: 'Update the session binding after a successful switch',
  })
  const keep = screen.getByRole('switch', {
    name: 'Keep the session binding when the channel is unavailable',
  })
  expect(children).not.toContainElement(keep)
  await userEvent.click(update)
  await userEvent.click(
    screen.getByRole('radio', { name: 'Require the original channel' })
  )
  expect(children).toBeVisible()
  expect(keep).toBeVisible()
  expect(keep).not.toHaveAttribute('aria-disabled', 'true')
  await userEvent.click(keep)
  await userEvent.click(
    screen.getByRole('radio', { name: 'Do not keep sessions' })
  )
  expect(keep).toBeVisible()
  expect(keep).not.toHaveAttribute('aria-disabled', 'true')
  expect(update).not.toHaveAttribute('aria-disabled', 'true')
  await userEvent.click(
    screen.getByRole('radio', {
      name: 'Prefer the original channel, allow switching',
    })
  )
  expect(children).toBeVisible()
  expect(update).toBeChecked()
  expect(keep).toBeChecked()
  await userEvent.click(
    screen.getByRole('switch', {
      name: 'Enable session affinity',
    })
  )
  expect(update).toHaveAttribute('aria-disabled', 'true')
  expect(keep).toHaveAttribute('aria-disabled', 'true')
  await userEvent.click(
    screen.getByRole('switch', {
      name: 'Enable session affinity',
    })
  )
  expect(api.patch).not.toHaveBeenCalled()
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(1))
  expect(vi.mocked(api.patch).mock.calls[0][1]).toEqual({
    options: {
      'channel_affinity_setting.session_mode': 'prefer',
      'channel_affinity_setting.switch_on_success': 'true',
      'channel_affinity_setting.keep_on_channel_disabled': 'true',
    },
  })
})

it('a failed save retains the edited retries and rules for another save', async () => {
  vi.mocked(api.patch).mockResolvedValue({
    data: { success: false, message: 'Save rejected' },
  })
  show()
  const retries = await screen.findByRole('spinbutton', {
    name: 'Maximum retries',
  })
  fireEvent.change(retries, { target: { value: '5' } })
  await userEvent.click(screen.getByRole('button', { name: 'Edit Rule' }))
  const dialog = screen.getByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox', { name: /^Name/ }), {
    target: { value: 'Unsaved rule' },
  })
  await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  expect(await screen.findByText('Save rejected')).toBeVisible()
  expect(retries).toHaveValue(5)
  expect(screen.getByRole('table')).toHaveTextContent('Unsaved rule')
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(2))
})

it.each([
  ['off', 'Do not keep sessions'],
  ['prefer', 'Prefer the original channel, allow switching'],
  ['strict', 'Require the original channel'],
])(
  'global default %s updates only inheriting rules without rewriting rule JSON',
  async (mode, label) => {
    const original = JSON.parse(
      policy.options['channel_affinity_setting.rules']
    )[0]
    const rulesJson = JSON.stringify([
      { ...original, name: 'Inherited session', session_mode: 'inherit' },
      { ...original, name: 'Strict session', session_mode: 'strict' },
      { ...original, name: 'Prefer session', session_mode: 'prefer' },
      { ...original, name: 'Off session', session_mode: 'off' },
      {
        ...original,
        name: 'Legacy session',
        session_mode: undefined,
        skip_retry_on_failure: true,
      },
    ])
    policy.options['channel_affinity_setting.rules'] = rulesJson
    show()
    await userEvent.click(await screen.findByRole('radio', { name: label }))
    const inherited = screen.getByRole('row', {
      name: /Inherited session.*X-Session/,
    })
    expect(inherited).toHaveTextContent(label)
    expect(inherited).toHaveTextContent('Inherit global default')
    expect(
      screen.getByRole('row', { name: /Strict session.*X-Session/ })
    ).toHaveTextContent('Require the original channel')
    expect(
      screen.getByRole('row', { name: /Prefer session.*X-Session/ })
    ).toHaveTextContent('Prefer the original channel, allow switching')
    expect(
      screen.getByRole('row', { name: /Off session.*X-Session/ })
    ).toHaveTextContent('Do not keep sessions')
    expect(
      screen.getByRole('row', { name: /Legacy session.*X-Session/ })
    ).toHaveTextContent('Require the original channel')
    expect(
      within(screen.getByRole('table')).getAllByText('Rule override')
    ).toHaveLength(4)
    expect(
      screen.queryByRole('radio', { name: 'Use per-rule settings' })
    ).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(1))
    expect(vi.mocked(api.patch).mock.calls[0][1]).toEqual({
      options: { 'channel_affinity_setting.session_mode': mode },
    })
    expect(policy.options['channel_affinity_setting.rules']).toBe(rulesJson)
    expect(screen.getByRole('radio', { name: label })).toBeChecked()
    await userEvent.click(
      within(inherited).getByRole('button', { name: 'Edit Rule' })
    )
    const dialog = screen.getByRole('dialog')
    expect(
      within(dialog).getByRole('combobox', { name: 'Session behavior' })
    ).toHaveValue('inherit')
    expect(dialog).toHaveTextContent(`Global default: ${label}`)
  }
)

it('disabling global affinity preserves every rule and saves zero retries as zero', async () => {
  show()
  fireEvent.change(
    await screen.findByRole('spinbutton', {
      name: 'Maximum retries',
    }),
    { target: { value: '0' } }
  )
  await userEvent.click(
    screen.getByRole('switch', {
      name: 'Enable session affinity',
    })
  )
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(1))
  expect(vi.mocked(api.patch).mock.calls[0][1]).toEqual({
    options: { RetryTimes: '0', 'channel_affinity_setting.enabled': 'false' },
  })
  expect(screen.getByRole('table')).toHaveTextContent('Session rule')
  expect(screen.getByRole('table')).toHaveTextContent('Disabled globally')
  expect(screen.getByRole('table')).toHaveTextContent('Do not keep sessions')
})

it('cache cleanup uses the existing cache API without saving the draft', async () => {
  vi.spyOn(api, 'delete').mockResolvedValue({ data: { success: true } })
  show()
  await userEvent.click(
    await screen.findByRole('button', { name: 'Clear All Cache' })
  )
  await userEvent.click(
    within(screen.getByRole('alertdialog')).getByRole('button', {
      name: 'Continue',
    })
  )
  await waitFor(() =>
    expect(api.delete).toHaveBeenCalledWith(
      '/api/option/channel_affinity_cache',
      { params: { all: true } }
    )
  )
  expect(api.patch).not.toHaveBeenCalled()
})

it('unavailable cache statistics show an unknown count and refresh recovers the summary', async () => {
  const get = vi.mocked(api.get).getMockImplementation()
  if (!get) throw new Error('API fixture is not initialized')
  let cacheAvailable = false
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/option/channel_affinity_cache' && !cacheAvailable) {
      return { data: { success: false, message: 'Cache service unavailable' } }
    }
    return get(url, config)
  })
  show()
  const section = await screen.findByRole('region', {
    name: 'Session rules',
  })
  const status = within(section).getByRole('status')
  await waitFor(() => expect(status).toHaveTextContent('Unavailable'))
  const row = within(section).getByRole('row', {
    name: /Session rule.*X-Session/,
  })
  expect(within(row).getByRole('cell', { name: '—' })).toBeVisible()
  cacheAvailable = true
  await userEvent.click(
    within(section).getByRole('button', { name: 'Refresh Cache' })
  )
  await waitFor(() => expect(status).toHaveTextContent(/2\s*\/\s*100,000/))
  expect(within(row).getByRole('cell', { name: '2' })).toBeVisible()
  expect(api.patch).not.toHaveBeenCalled()
})

it.each([
  ['zhCN', /100,000/, '3,600 seconds'],
  ['zhTW', /100,000/, '3,600 seconds'],
  ['en', /100,000/, '3,600 seconds'],
  ['ja', /100,000/, '3,600 seconds'],
  ['fr', /100\s000/, /3\s600 seconds/],
  ['ru', /100\s000/, /3\s600 seconds/],
  ['vi', /100\.000/, '3.600 seconds'],
  ['invalid_locale', /100,000/, '3,600 seconds'],
] as const)(
  'renders cache statistics and TTL with the project language code %s and updates formatting after a language switch',
  async (language, capacity, ttl) => {
    const rules = JSON.parse(options['channel_affinity_setting.rules'])
    rules[0].ttl_seconds = 3600
    policy.options['channel_affinity_setting.rules'] = JSON.stringify(rules)
    await i18next.changeLanguage(language)

    show()

    const section = await screen.findByRole('region', { name: 'Session rules' })
    const status = within(section).getByRole('status')
    await waitFor(() => expect(status).toHaveTextContent(capacity))
    const table = within(section).getByRole('table')
    expect(within(table).getByRole('cell', { name: ttl })).toBeVisible()
    expect(within(table).getByRole('cell', { name: '2' })).toBeVisible()

    await act(async () => {
      await i18next.changeLanguage('fr')
    })

    await waitFor(() => expect(status).toHaveTextContent(/2\s*\/\s*100\s000/))
    expect(
      within(table).getByRole('cell', { name: /3\s600 seconds/ })
    ).toBeVisible()
    expect(api.patch).not.toHaveBeenCalled()
  }
)
