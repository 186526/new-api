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
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { options, policy, client, show } from './routing-fixture'

it('switching between visual and JSON editing preserves the shared draft', async () => {
  show()
  fireEvent.change(
    await screen.findByRole('spinbutton', {
      name: 'Maximum retries',
    }),
    { target: { value: '7' } }
  )
  await userEvent.click(screen.getByRole('tab', { name: 'JSON' }))
  const editor = await screen.findByRole('textbox', { name: 'Rules JSON' })
  const updated = JSON.parse(options['channel_affinity_setting.rules'])
  updated[0].name = 'JSON rule'
  fireEvent.input(editor, { target: { value: JSON.stringify(updated) } })
  await userEvent.click(screen.getByRole('tab', { name: 'Visual' }))
  expect(screen.getByRole('table')).toHaveTextContent('JSON rule')
  expect(
    screen.getByRole('spinbutton', {
      name: 'Maximum retries',
    })
  ).toHaveValue(7)
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(1))
  expect(policy.options.RetryTimes).toBe('7')
  expect(
    JSON.parse(policy.options['channel_affinity_setting.rules'])[0]
  ).toMatchObject({ name: 'JSON rule', future_field: { retained: true } })
})

it('editing a rule without a session mode saves the chosen override with the retries', async () => {
  const legacyRules = JSON.parse(options['channel_affinity_setting.rules'])
  delete legacyRules[0].session_mode
  policy.options = {
    ...options,
    'channel_affinity_setting.rules': JSON.stringify(legacyRules),
  }
  show()
  await screen.findByRole('table')
  fireEvent.change(
    await screen.findByRole('spinbutton', {
      name: 'Maximum retries',
    }),
    { target: { value: '4' } }
  )
  await userEvent.click(screen.getByRole('button', { name: 'Edit Rule' }))
  const dialog = screen.getByRole('dialog')
  const behavior = within(dialog).getByRole('combobox', {
    name: 'Session behavior',
  })
  expect(behavior).toHaveValue('prefer')
  await userEvent.selectOptions(behavior, 'strict')
  fireEvent.change(within(dialog).getByRole('textbox', { name: /^Name/ }), {
    target: { value: 'Renamed rule' },
  })
  await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(1))
  expect(policy.options.RetryTimes).toBe('4')
  const savedRule = JSON.parse(
    policy.options['channel_affinity_setting.rules']
  )[0]
  expect(savedRule).toHaveProperty('session_mode', 'strict')
  expect(savedRule).toMatchObject({
    name: 'Renamed rule',
    skip_retry_on_failure: false,
    include_using_group: false,
    param_override_template: { temperature: 0 },
    future_field: { retained: true },
  })
})

it('switches a rule between inheritance and override while preserving other rules', async () => {
  const rules = JSON.parse(options['channel_affinity_setting.rules'])
  const second = {
    ...rules[0],
    name: 'Strict session',
    session_mode: 'strict',
    skip_retry_on_failure: true,
  }
  rules.push(second)
  policy.options['channel_affinity_setting.rules'] = JSON.stringify(rules)
  policy.options['channel_affinity_setting.session_mode'] = 'prefer'
  show()
  await screen.findByRole('table')
  await userEvent.click(
    within(
      screen.getByRole('row', { name: /Session rule.*X-Session/ })
    ).getByRole('button', { name: 'Edit Rule' })
  )
  let dialog = screen.getByRole('dialog')
  await userEvent.selectOptions(
    within(dialog).getByRole('combobox', { name: 'Session behavior' }),
    'inherit'
  )
  await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  expect(
    screen.getByRole('row', { name: /Session rule.*X-Session/ })
  ).toHaveTextContent('Inherit global default')
  await userEvent.click(
    screen.getByRole('radio', { name: 'Require the original channel' })
  )
  expect(
    screen.getByRole('row', { name: /Session rule.*X-Session/ })
  ).toHaveTextContent('Require the original channel')
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(1))
  expect(
    JSON.parse(policy.options['channel_affinity_setting.rules'])[0].session_mode
  ).toBe('inherit')
  await userEvent.click(
    within(
      screen.getByRole('row', { name: /Session rule.*X-Session/ })
    ).getByRole('button', { name: 'Edit Rule' })
  )
  dialog = screen.getByRole('dialog')
  expect(
    within(dialog).getByRole('combobox', { name: 'Session behavior' })
  ).toHaveValue('inherit')
  await userEvent.selectOptions(
    within(dialog).getByRole('combobox', { name: 'Session behavior' }),
    'off'
  )
  await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  expect(
    screen.getByRole('row', { name: /Session rule.*X-Session/ })
  ).toHaveTextContent('Do not keep sessions')
  expect(
    screen.getByRole('row', { name: /Strict session.*X-Session/ })
  ).toHaveTextContent('Require the original channel')
  expect(
    screen.getByRole('radio', { name: 'Require the original channel' })
  ).toBeChecked()
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(2))
  expect(policy.options['channel_affinity_setting.session_mode']).toBe('strict')
  const savedRules = JSON.parse(
    policy.options['channel_affinity_setting.rules']
  )
  expect(savedRules[0]).toMatchObject({
    session_mode: 'off',
    param_override_template: { temperature: 0 },
    future_field: { retained: true },
  })
  expect(savedRules[1]).toEqual(second)
})

it('a new blank rule inherits the global default', async () => {
  show()
  await userEvent.click(await screen.findByRole('button', { name: 'Add Rule' }))
  await userEvent.click(screen.getByRole('menuitem', { name: 'Blank Rule' }))
  expect(
    within(screen.getByRole('dialog')).getByRole('combobox', {
      name: 'Session behavior',
    })
  ).toHaveValue('inherit')
})

it('refreshing settings preserves unsaved rule and retry edits', async () => {
  show()
  fireEvent.change(
    await screen.findByRole('spinbutton', {
      name: 'Maximum retries',
    }),
    { target: { value: '7' } }
  )
  await userEvent.click(screen.getByRole('button', { name: 'More actions' }))
  await userEvent.click(screen.getByRole('menuitem', { name: 'Delete Rule' }))
  await userEvent.click(
    within(screen.getByRole('alertdialog')).getByRole('button', {
      name: 'Delete Rule',
    })
  )
  policy.options = {
    ...policy.options,
    'channel_affinity_setting.default_ttl_seconds': '120',
  }
  await act(async () => {
    await client.invalidateQueries({ queryKey: ['request-policy'] })
  })
  expect(
    screen.getByRole('spinbutton', {
      name: 'Maximum retries',
    })
  ).toHaveValue(7)
  await userEvent.click(
    screen.getByRole('button', { name: 'Affinity cache settings' })
  )
  await waitFor(() =>
    expect(
      screen.getByRole('spinbutton', {
        name: 'Default session lifetime (seconds)',
      })
    ).toHaveValue(120)
  )
  expect(screen.getByText('No rules yet')).toBeVisible()
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(1))
  expect(vi.mocked(api.patch).mock.calls[0][1]).toEqual({
    options: { RetryTimes: '7', 'channel_affinity_setting.rules': '[]' },
  })
})

it('invalid JSON stays editable and prevents saving', async () => {
  show()
  await userEvent.click(await screen.findByRole('tab', { name: 'JSON' }))
  const editor = await screen.findByRole('textbox', { name: 'Rules JSON' })
  fireEvent.input(editor, { target: { value: '[' } })
  expect(screen.getByRole('button', { name: 'Add Rule' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Fill Templates' })).toBeDisabled()
  await userEvent.click(screen.getByRole('tab', { name: 'Visual' }))
  expect(screen.getByRole('tab', { name: 'JSON' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  expect(editor).toHaveValue('[')
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  expect(await screen.findByText('Invalid rules JSON format')).toBeVisible()
  expect(editor).toHaveValue('[')
  expect(api.patch).not.toHaveBeenCalled()
})

it('keyboard navigation switches editor tabs and restores the visual draft', async () => {
  const user = userEvent.setup()
  show()
  const visual = await screen.findByRole('tab', { name: 'Visual' })
  visual.focus()
  await user.keyboard('{ArrowRight}{Enter}')
  expect(screen.getByRole('tab', { name: 'JSON' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  expect(
    await screen.findByRole('textbox', { name: 'Rules JSON' })
  ).toBeVisible()
  await user.keyboard('{ArrowLeft}{Enter}')
  expect(visual).toHaveAttribute('aria-selected', 'true')
  expect(screen.getByRole('table')).toHaveTextContent('Session rule')
  expect(screen.getByRole('button', { name: 'Add Rule' })).toBeEnabled()
  expect(api.patch).not.toHaveBeenCalled()
})

it('cancelling deletion from the rule menu leaves the rule in the draft', async () => {
  show()
  await userEvent.click(
    await screen.findByRole('button', { name: 'More actions' })
  )
  await userEvent.click(screen.getByRole('menuitem', { name: 'Delete Rule' }))
  const dialog = screen.getByRole('alertdialog')
  expect(dialog).toHaveTextContent('Session rule')
  await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(screen.getByRole('table')).toHaveTextContent('Session rule')
  await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  expect(api.patch).not.toHaveBeenCalled()
})

it('the empty state can fill templates without saving them to the server', async () => {
  policy.options['channel_affinity_setting.rules'] = '[]'
  show()
  const panel = await screen.findByRole('tabpanel', { name: 'Visual' })
  expect(within(panel).getByText('No rules yet')).toBeVisible()
  await userEvent.click(
    within(panel).getByRole('button', { name: 'Fill Templates' })
  )
  expect(screen.getByRole('table')).toHaveTextContent('codex cli trace')
  expect(screen.getByRole('table')).toHaveTextContent('claude cli trace')
  expect(screen.queryByText('No rules yet')).not.toBeInTheDocument()
  expect(api.patch).not.toHaveBeenCalled()
})

it('long rule fields stay in a keyboard-scrollable table and reveal the full name on focus', async () => {
  const rule = JSON.parse(options['channel_affinity_setting.rules'])[0]
  const name =
    'Production Codex CLI session rule for shared multi-region inference channels'
  policy.options['channel_affinity_setting.rules'] = JSON.stringify([
    {
      ...rule,
      name,
      key_sources: [
        {
          type: 'gjson',
          path: 'metadata.session.conversation.trace.identifiers.primary_cache_key',
        },
      ],
    },
  ])
  show()
  const region = await screen.findByRole('region', {
    name: 'Session rules table',
  })
  expect(region).toHaveAttribute('tabindex', '0')
  expect(region).toHaveClass('overflow-x-auto')
  expect(within(region).getByRole('table')).toHaveClass('table-fixed')
  const nameCell = within(region).getByText(name)
  expect(nameCell).toHaveClass('truncate')
  act(() => region.focus())
  await userEvent.tab()
  expect(nameCell.closest('[tabindex]')).toHaveFocus()
  await waitFor(() => expect(screen.getAllByText(name)).toHaveLength(2))
  expect(
    within(region).getByRole('button', { name: 'More actions' })
  ).toBeEnabled()
})
