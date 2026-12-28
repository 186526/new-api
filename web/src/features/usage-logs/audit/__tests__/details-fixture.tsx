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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, cleanup } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactElement } from 'react'
import { afterEach, vi } from 'vitest'

import type { AuditLog } from '../api'
import { AuditLogDetailsDialog } from '../components/audit-log-details-dialog'

export const userAgent =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/152.0.0.0 Safari/537.36'
export const entry: AuditLog = {
  event_id: 'audit-event-1',
  user_id: 1,
  username: 'root',
  actor_role: 100,
  created_at: 1788600600,
  category: 'operation',
  action: 'channel.update',
  token_ref: '',
  ip: '::1',
  user_agent: userAgent,
  method: 'PUT',
  route: '/api/channel/',
  status: 200,
  success: true,
  request_id: '20260905092951096890008268d9d6b7oeNCj3',
  content: 'Updated channel batch (ID: 42)',
  other: {
    admin_info: {
      admin_id: 1,
      admin_username: 'root',
      admin_role: 100,
      auth_method: 'session',
    },
    op: {
      action: 'channel.update',
      params: { id: 42, name: 'batch', changed_fields: [] },
    },
  },
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

export function renderWithQueryClient(ui: ReactElement) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>)
}

export async function openDetails(log: AuditLog = entry) {
  renderWithQueryClient(<AuditLogDetailsDialog entry={log} />)
  const trigger = screen.getByRole('button', { name: 'Details' })
  trigger.focus()
  await userEvent.keyboard('{Enter}')
  return {
    trigger,
    dialog: await screen.findByRole('dialog', { name: 'Log Details' }),
  }
}
