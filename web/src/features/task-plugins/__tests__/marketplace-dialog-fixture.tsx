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

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import type userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, vi } from 'vitest'

import {
  MarketplaceInstallDialog,
  type MarketplaceInstallTarget,
} from '../components/marketplace-install-dialog'

const mocks = vi.hoisted(() => ({
  getTaskPlugin: vi.fn(),
  installMarketplacePlugin: vi.fn(),
  activateTaskPlugin: vi.fn(),
}))
vi.mock('../api', () => mocks)
export const api = mocks
const clients: QueryClient[] = []
export const source =
  '// comment\nconst plugin = "demo";\nfunction run() { return 42 }'
export function renderDialog(
  upgrade = false,
  sha256 = createHash('sha256').update(source).digest('hex'),
  multiple = false,
  installedVersion = '1.0'
) {
  return renderMarketplace({ upgrade, sha256, multiple, installedVersion })
}

export function renderMarketplace({
  upgrade,
  sha256,
  multiple = false,
  installedVersion = '1.0',
  kind,
}: {
  upgrade: boolean
  sha256: string
  multiple?: boolean
  installedVersion?: string
  kind?: string
}) {
  const target: MarketplaceInstallTarget = {
    source: { name: 'Official', index_url: 'https://example.com/index.json' },
    plugin: {
      key: 'demo',
      name: 'Demo',
      latest: '1.1',
      versions: [
        {
          version: '1.1',
          path: 'plugin.js',
          kind,
          sha256,
          baseUrl: `https://example.com/${'long-path/'.repeat(15)}`,
        },
      ],
    },
    version: '1.1',
    installState: upgrade
      ? { status: 'upgradable', installedVersion, latestVersion: '1.1' }
      : { status: 'not_installed' },
  }
  if (multiple) {
    target.plugin.versions.push({
      version: '1.0',
      path: 'old.js',
      baseUrl: 'https://old.example.com',
      sha256: createHash('sha256').update('const old = 0').digest('hex'),
    })
  }
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const onOpenChange = vi.fn()
  const view = render(
    <QueryClientProvider client={client}>
      <MarketplaceInstallDialog target={target} onOpenChange={onOpenChange} />
    </QueryClientProvider>
  )
  return {
    client,
    onOpenChange,
    reopen: () => {
      view.rerender(
        <QueryClientProvider client={client}>
          <MarketplaceInstallDialog target={null} onOpenChange={onOpenChange} />
        </QueryClientProvider>
      )
      view.rerender(
        <QueryClientProvider client={client}>
          <MarketplaceInstallDialog
            target={target}
            onOpenChange={onOpenChange}
          />
        </QueryClientProvider>
      )
    },
  }
}
beforeEach(() => {
  vi.stubGlobal('crypto', webcrypto)
})
afterEach(() => {
  clients.forEach((client) => client.clear())
  clients.length = 0
  vi.unstubAllGlobals()
  vi.resetAllMocks()
})
export async function confirmPermissions(
  user: ReturnType<typeof userEvent.setup>
) {
  const prompt = await screen.findByRole('alertdialog')
  expect(api.installMarketplacePlugin).not.toHaveBeenCalled()
  await user.click(within(prompt).getByRole('button', { name: 'Install' }))
}
