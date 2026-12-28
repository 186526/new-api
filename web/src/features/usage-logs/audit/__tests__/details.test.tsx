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
import { screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import type { AuditLog } from '../api'
import { userAgent, entry, openDetails } from './details-fixture'

it('renders the channel update as a readable summary and compact operation rows without JSON or empty token fields', async () => {
  const { dialog } = await openDetails()
  expect(
    within(dialog).getByText('Updated channel batch (ID: 42)')
  ).toBeVisible()
  expect(
    within(dialog).getByText('Field change details were not recorded')
  ).toBeVisible()
  expect(within(dialog).getByText('root')).toBeVisible()
  expect(within(dialog).getByText('Session')).toBeVisible()
  expect(within(dialog).getByText(userAgent)).toBeVisible()
  expect(within(dialog).queryByText('Token identifier')).not.toBeInTheDocument()
  expect(
    within(dialog).queryByRole('button', { name: /Expand|Collapse/ })
  ).not.toBeInTheDocument()
  expect(dialog.querySelector('pre')).not.toBeInTheDocument()
  expect(dialog).not.toHaveTextContent('changed_fields')
})

it('aligns every request field in the same label and value columns', async () => {
  const { dialog } = await openDetails({
    ...entry,
    token_ref: 'token-fingerprint',
  })
  for (const label of [
    'Method',
    'HTTP',
    'IP',
    'Client',
    'Route',
    'Request ID',
    'Token identifier',
  ]) {
    const row = within(dialog).getByText(label, { exact: true }).parentElement
    expect(row).toHaveClass(
      'grid',
      'grid-cols-[5.25rem_minmax(0,1fr)]',
      'sm:grid-cols-[7rem_minmax(0,1fr)]'
    )
  }
})

it('shows long values in full, copies the complete identifier, and restores focus when dismissed', async () => {
  const user = userEvent.setup()
  const writeText = vi
    .spyOn(navigator.clipboard, 'writeText')
    .mockResolvedValue()
  const requestId = `request-${'x'.repeat(100)}`
  const { trigger, dialog } = await openDetails({
    ...entry,
    request_id: requestId,
  })
  expect(within(dialog).getByText(requestId)).toBeVisible()
  expect(within(dialog).getByText(requestId)).not.toHaveClass('truncate')
  expect(
    within(dialog).queryByRole('button', { name: /Expand|Collapse/ })
  ).not.toBeInTheDocument()
  await user.click(
    within(dialog).getByRole('button', { name: 'Copy Request ID' })
  )
  expect(writeText).toHaveBeenCalledWith(requestId)
  expect(within(dialog).getByText(userAgent)).toBeVisible()
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  await waitFor(() => expect(trigger).toHaveFocus())
})

it.each([
  [
    'channel.status_update',
    { id: 42, status: 2, changed: false },
    ['Disabled', 'No'],
  ],
  [
    'channel.status_update_batch',
    { count: 0, total: 3, status: 1 },
    ['Enabled', '0 / 3'],
  ],
  ['user.create', { username: 'alice', role: 10 }, ['admin', 'alice']],
])(
  'formats known parameters for %s without losing zero or false',
  async (action, params, values) => {
    const { dialog } = await openDetails({
      ...entry,
      action,
      other: { op: { action, params } },
    })
    for (const value of values) {
      expect(
        within(dialog)
          .getAllByText(value)
          .some((node) => node.textContent === value)
      ).toBe(true)
    }
  }
)

it('translates changed field names and shows unknown nested metadata as readable fields', async () => {
  const { dialog } = await openDetails({
    ...entry,
    other: {
      op: {
        action: 'channel.update',
        params: {
          id: 42,
          name: 'batch',
          changed_fields: ['models', 'group'],
          custom: { attempts: 0, permitted: false },
        },
      },
    },
  })
  expect(within(dialog).getByText('Models, Group')).toBeVisible()
  expect(within(dialog).getByText('custom')).toBeVisible()
  expect(
    within(dialog).queryByRole('button', { name: 'custom' })
  ).not.toBeInTheDocument()
  expect(within(dialog).getByText('attempts')).toBeVisible()
  expect(within(dialog).getByText('0')).toBeVisible()
  expect(within(dialog).getByText('No')).toBeVisible()
  expect(dialog).not.toHaveTextContent('[object Object]')
  expect(dialog.querySelector('pre')).not.toBeInTheDocument()
})

it.each([null, undefined, '', '{broken', [], 42])(
  'preserves request details when metadata is missing or invalid (%s)',
  async (other) => {
    const { dialog } = await openDetails({
      ...entry,
      other: other as unknown as AuditLog['other'],
    })
    expect(within(dialog).getByText(entry.request_id)).toBeVisible()
    expect(within(dialog).getByText(entry.ip)).toBeVisible()
    expect(dialog).not.toHaveTextContent('{broken')
    expect(dialog.querySelector('pre')).not.toBeInTheDocument()
  }
)

it.each([
  [
    'login',
    'login',
    { method: 'password' },
    'Logged in successfully via Password',
  ],
  ['security', 'user.2fa_enable', {}, 'Enabled two-factor authentication'],
  ['access_token', 'access_token.request', {}, 'Access Token'],
])(
  'shows summary and result for %s records',
  async (category, action, params, summary) => {
    const { dialog } = await openDetails({
      ...entry,
      category,
      action,
      actor_role: 1,
      content: '',
      success: false,
      status: 403,
      other: { op: { action, params } },
    })
    expect(within(dialog).getAllByText(summary).length).toBeGreaterThan(0)
    expect(within(dialog).getByText('Failed')).toBeVisible()
    expect(within(dialog).getByText('403')).toBeVisible()
    expect(within(dialog).queryByText('root')).not.toBeInTheDocument()
    expect(within(dialog).getByText('user')).toBeVisible()
  }
)
