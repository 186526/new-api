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
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { expect, it, vi } from 'vitest'

import zh from '@/i18n/locales/zh.json'
import type { PermissionResourceDef } from '@/lib/admin-permissions'
import { api } from '@/lib/api'
import dayjs from '@/lib/dayjs'

import type { AuditLog } from '../api'
import { AuditLogDetailsDialog } from '../components/audit-log-details-dialog'
import { buildAuditDetails } from '../lib/audit-details'
import { entry, renderWithQueryClient, openDetails } from './details-fixture'

it.each([
  [100, 'root'],
  [10, 'admin'],
  [1, 'user'],
] as const)('keeps role %i as %s in Chinese', async (role, label) => {
  const i18n = createInstance()
  await i18n.init({ lng: 'zh', resources: { zh } })
  const log = {
    ...entry,
    actor_role: role,
    other: {
      admin_info: { admin_username: 'literal-name', admin_role: role },
      op: { action: 'channel.update', params: { id: 42, name: 'batch' } },
    },
  }
  renderWithQueryClient(
    <I18nextProvider i18n={i18n}>
      <AuditLogDetailsDialog entry={log} />
    </I18nextProvider>
  )
  await userEvent.click(screen.getByRole('button', { name: '详情' }))
  const dialog = await screen.findByRole('dialog', { name: '日志详情' })
  expect(within(dialog).getByText(label)).toBeVisible()
  expect(within(dialog).getByText('literal-name (ID: 1)')).toBeVisible()
})

it('uses the returned authentication method for personal access records', async () => {
  const { dialog } = await openDetails({
    ...entry,
    auth_method: 'access_token',
  })
  expect(within(dialog).getByText('Access Token')).toBeVisible()
  expect(within(dialog).queryByText('Session')).not.toBeInTheDocument()
})

it.each([
  ['token.create', '创建 API 令牌「1」（ID: 11）'],
  ['token.update', '更新 API 令牌「1」（ID: 11）'],
  ['token.status_update', '更新 API 令牌「1」（ID: 11）'],
  ['token.delete', '删除 API 令牌「1」（ID: 11）'],
  ['token.delete_batch', '批量删除 API 令牌'],
  ['token.key_view', '查看 API 令牌「1」的密钥（ID: 11）'],
  ['token.key_view_batch', '批量查看 API 令牌密钥'],
])('localizes the neutral event summary for %s', async (action, summary) => {
  const i18n = createInstance()
  await i18n.init({ lng: 'zh', resources: { zh } })
  const detail = buildAuditDetails(
    {
      ...entry,
      category: 'security',
      action,
      content: '',
      other: { op: { action, params: { id: 11, name: '1' } } },
    },
    i18n.t
  )
  expect(detail.summary).toBe(summary)
})

it.each([
  [[], 'No changes'],
  [
    ['remain_quota', 'auto_groups', 'cross_group_retry'],
    'Remaining quota, Auto Group Chain, Cross-group retry',
  ],
  [['allow_user_quota_query'], 'Allow querying user quota'],
])(
  'describes token configuration changes %j',
  async (changedFields, expected) => {
    const { dialog } = await openDetails({
      ...entry,
      category: 'security',
      action: 'token.update',
      other: {
        op: {
          action: 'token.update',
          params: { id: 42, name: 'client', changed_fields: changedFields },
        },
      },
    })
    expect(within(dialog).getAllByText(expected).length).toBeGreaterThan(0)
  }
)

it.each([
  [1, 2, 'Enabled', 'Disabled'],
  [3, 4, 'Expired', 'Exhausted'],
])(
  'formats token status transitions %i to %i',
  async (from, to, before, after) => {
    const { dialog } = await openDetails({
      ...entry,
      category: 'security',
      action: 'token.status_update',
      other: { op: { action: 'token.status_update', params: { from, to } } },
    })
    expect(
      within(dialog).getAllByText(`${before} → ${after}`).length
    ).toBeGreaterThan(0)
  }
)

it('shows a failed token batch attempt without implying completion', async () => {
  const { dialog } = await openDetails({
    ...entry,
    category: 'security',
    action: 'token.key_view_batch',
    content: '',
    success: false,
    other: {
      op: {
        action: 'token.key_view_batch',
        params: {
          total: 101,
          requested_ids: [42],
          requested_ids_truncated: true,
        },
      },
    },
  })
  expect(within(dialog).getByText('View API token keys in batch')).toBeVisible()
  expect(within(dialog).getByText('Failed')).toBeVisible()
  expect(within(dialog).getByText('Requested token IDs')).toBeVisible()
  expect(
    within(dialog).getByText(
      'Only the first 1 IDs were recorded (101 requested)'
    )
  ).toBeVisible()
  expect(within(dialog).queryByText('Count')).not.toBeInTheDocument()
})

it('shows explicit token identity before the operator and request sections', async () => {
  const { dialog } = await openDetails({
    ...entry,
    action: 'token.create',
    other: { op: { action: 'token.create', params: { id: 11, name: '1' } } },
  })
  expect(
    within(dialog).getByText('Create API token “1” (ID: 11)')
  ).toBeVisible()
  const name = within(dialog).getByText('Token Name')
  const id = within(dialog).getByText('Token ID')
  expect(name.parentElement).toHaveTextContent('1')
  expect(id.parentElement).toHaveTextContent('11')
  expect(
    name.compareDocumentPosition(within(dialog).getByText('Request')) &
      Node.DOCUMENT_POSITION_FOLLOWING
  ).toBeTruthy()
  expect(within(dialog).queryByText('Target')).not.toBeInTheDocument()
})

it.each([
  [{ id: 11 }, 'Create API token (ID: 11)'],
  [{ name: '1' }, 'Create API token “1”'],
  [{}, 'Create API token · Target not recorded'],
])(
  'describes incomplete token targets without inventing values (%j)',
  async (params, summary) => {
    const { dialog } = await openDetails({
      ...entry,
      action: 'token.create',
      other: { op: { action: 'token.create', params } },
    })
    expect(within(dialog).getByText(summary)).toBeVisible()
  }
)

it('distinguishes unchanged state from missing change metadata', async () => {
  const i18n = createInstance()
  await i18n.init({ lng: 'en' })
  const unchanged = buildAuditDetails(
    {
      ...entry,
      action: 'token.status_update',
      other: {
        op: { action: 'token.status_update', params: { from: 1, to: 1 } },
      },
    },
    i18n.t
  )
  const missing = buildAuditDetails(
    {
      ...entry,
      action: 'token.update',
      other: { op: { action: 'token.update', params: {} } },
    },
    i18n.t
  )
  expect(unchanged.tokenOperation?.description).toBe('State unchanged: Enabled')
  expect(missing.tokenOperation?.description).toBe(
    'Field change details were not recorded'
  )
})

it('does not present recorded changes as completed when the operation failed', async () => {
  const { dialog } = await openDetails({
    ...entry,
    success: false,
    action: 'token.update',
    other: {
      op: {
        action: 'token.update',
        params: {
          id: 11,
          name: 'production',
          changed_fields: ['remain_quota'],
        },
      },
    },
  })
  expect(within(dialog).getByText('Failed')).toBeVisible()
  expect(within(dialog).queryByText('Changed Fields')).not.toBeInTheDocument()
  expect(within(dialog).queryByText(/Changed fields:/)).not.toBeInTheDocument()
})

it('renders batch IDs compactly, copies the full list and preserves an empty result', async () => {
  const user = userEvent.setup()
  const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
  const { dialog } = await openDetails({
    ...entry,
    action: 'token.key_view_batch',
    other: {
      op: {
        action: 'token.key_view_batch',
        params: {
          total: 3,
          count: 0,
          requested_ids: [11, 11, 12],
          returned_ids: [],
        },
      },
    },
  })
  expect(within(dialog).getByText('11, 11, 12')).toBeVisible()
  expect(
    within(dialog).getByText('Returned token IDs').parentElement
  ).toHaveTextContent('None')
  expect(
    within(dialog).getByText('Returned keys').parentElement
  ).toHaveTextContent('0')
  await user.click(
    within(dialog).getByRole('button', { name: 'Copy Requested token IDs' })
  )
  expect(copy).toHaveBeenCalledWith('11, 11, 12')
})

const scopeResources: PermissionResourceDef[] = [
  {
    resource: 'profile',
    label_key: 'Profile',
    actions: [
      { action: 'read', label_key: 'View', description_key: '' },
      { action: 'write', label_key: 'Edit', description_key: '' },
    ],
  },
  {
    resource: 'user',
    label_key: 'Users',
    actions: [
      { action: 'read', label_key: 'View', description_key: '' },
      { action: 'write', label_key: 'Edit', description_key: '' },
    ],
  },
]

function generatedToken(params: Record<string, unknown>): AuditLog {
  return {
    ...entry,
    category: 'security',
    action: 'access_token.generate',
    route: '/api/user/access_tokens',
    method: 'POST',
    content: '',
    other: { op: { action: 'access_token.generate', params } },
  }
}

it('describes granted scopes by label and only counts unknown ones', async () => {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', resources: {} })
  const log = generatedToken({
    token_id: 3,
    name: 'deploy',
    scopes: ['profile:read', 'profile:write', 'retired:read', 'user:read'],
    expires_at: 1788600600,
    token_ref: 'd'.repeat(64),
  })
  const detail = buildAuditDetails(log, i18n.t, { scopeResources })
  expect(detail.summary).toBe('Created an access token')
  expect(detail.fields).toEqual(
    expect.arrayContaining([
      {
        label: 'Permissions',
        value: {
          Profile: 'View, Edit',
          Users: 'View',
          Other: '1 permissions are no longer available',
        },
      },
      {
        label: 'Expiration',
        value: dayjs.unix(1788600600).format('YYYY-MM-DD HH:mm:ss'),
      },
    ])
  )
  expect(JSON.stringify(detail)).not.toMatch(/profile:|user:|retired/)

  const unknown = buildAuditDetails(
    generatedToken({ scopes: ['retired:read', 'retired:write'] }),
    i18n.t,
    { scopeResources }
  )
  expect(unknown.fields).toEqual([
    { label: 'Permissions', value: '2 permissions are no longer available' },
  ])

  const unloaded = buildAuditDetails(log, i18n.t)
  expect(unloaded.summary).toBe('Created an access token')
  expect(unloaded.fields).toContainEqual({
    label: 'Permissions',
    value: '4 permissions',
  })
  expect(JSON.stringify(unloaded)).not.toMatch(/profile:|user:|retired/)
})

it('shows a token without expiry as never expiring', async () => {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', resources: {} })
  const detail = buildAuditDetails(
    generatedToken({ scopes: ['profile:read'], expires_at: 0 }),
    i18n.t,
    { scopeResources }
  )
  expect(detail.fields).toContainEqual({
    label: 'Expiration',
    value: 'Never expires',
  })
})

it('shows the previous grant next to the new one after a permission change', async () => {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', resources: {} })
  const detail = buildAuditDetails(
    {
      ...generatedToken({}),
      action: 'access_token.update',
      route: '/api/user/access_tokens/3',
      method: 'PATCH',
      other: {
        op: {
          action: 'access_token.update',
          params: {
            token_id: 3,
            name: 'deploy',
            scopes: ['profile:read', 'user:read'],
            previous_scopes: ['profile:read', 'retired:read'],
            token_ref: 'd'.repeat(64),
          },
        },
      },
    },
    i18n.t,
    { scopeResources }
  )
  expect(detail.summary).toBe('Changed access token permissions')
  expect(detail.fields).toEqual(
    expect.arrayContaining([
      { label: 'Permissions', value: { Profile: 'View', Users: 'View' } },
      {
        label: 'Previous permissions',
        value: {
          Profile: 'View',
          Other: '1 permissions are no longer available',
        },
      },
    ])
  )
  expect(JSON.stringify(detail)).not.toMatch(/profile:|user:|retired/)
})

it('labels account operation parameters', async () => {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', resources: {} })
  const detail = buildAuditDetails(
    {
      ...entry,
      category: 'security',
      action: 'user.update',
      other: {
        op: {
          action: 'user.update',
          params: {
            legacy: true,
            revoked_access_tokens: 2,
            verification_method: 'passkey',
            password_reset: true,
            admin_permissions_updated: false,
            provider_id: 5,
          },
        },
      },
    },
    i18n.t
  )
  expect(detail.fields).toEqual([
    { label: 'Legacy token', value: true },
    { label: 'Revoked access tokens', value: 2 },
    { label: 'Verification method', value: 'Passkey' },
    { label: 'Reset password', value: true },
    { label: 'Admin permissions updated', value: false },
    { label: 'Provider ID', value: 5 },
  ])
})

it('loads scope labels for a generated token when its details open', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { resources: scopeResources } },
  })
  const i18n = createInstance()
  await i18n.init({ lng: 'zh', resources: { zh } })
  renderWithQueryClient(
    <I18nextProvider i18n={i18n}>
      <AuditLogDetailsDialog
        entry={generatedToken({
          token_id: 3,
          name: 'deploy',
          scopes: ['profile:read', 'profile:write', 'retired:read'],
          expires_at: 0,
        })}
      />
    </I18nextProvider>
  )
  expect(get).not.toHaveBeenCalled()
  await userEvent.click(screen.getByRole('button', { name: '详情' }))
  const dialog = await screen.findByRole('dialog', { name: '日志详情' })
  expect(await within(dialog).findByText('查看, 编辑')).toBeVisible()
  expect(get).toHaveBeenCalledWith(
    '/api/user/access_tokens/scopes',
    expect.anything()
  )
  expect(within(dialog).getByText('个人资料')).toBeVisible()
  expect(within(dialog).getByText('1 项权限不在当前权限目录中')).toBeVisible()
  expect(within(dialog).getByText('永不过期')).toBeVisible()
  expect(dialog).not.toHaveTextContent(/profile:|retired/)
})

it('loads scope labels for a permission change when its details open', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { resources: scopeResources } },
  })
  const i18n = createInstance()
  await i18n.init({ lng: 'zh', resources: { zh } })
  renderWithQueryClient(
    <I18nextProvider i18n={i18n}>
      <AuditLogDetailsDialog
        entry={{
          ...generatedToken({}),
          action: 'access_token.update',
          route: '/api/user/access_tokens/3',
          method: 'PATCH',
          other: {
            op: {
              action: 'access_token.update',
              params: {
                token_id: 3,
                name: 'deploy',
                scopes: ['user:read'],
                previous_scopes: ['profile:read', 'profile:write'],
              },
            },
          },
        }}
      />
    </I18nextProvider>
  )
  await userEvent.click(screen.getByRole('button', { name: '详情' }))
  const dialog = await screen.findByRole('dialog', { name: '日志详情' })
  expect(await within(dialog).findByText('查看, 编辑')).toBeVisible()
  expect(get).toHaveBeenCalledWith(
    '/api/user/access_tokens/scopes',
    expect.anything()
  )
  expect(within(dialog).getByText('原权限')).toBeVisible()
  expect(within(dialog).getByText('用户')).toBeVisible()
  expect(dialog).not.toHaveTextContent(/profile:|user:/)
})

it('does not load scope labels for other records', async () => {
  const get = vi.spyOn(api, 'get')
  await openDetails()
  expect(get).not.toHaveBeenCalled()
})
