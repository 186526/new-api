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
import { cleanup, renderHook } from '@testing-library/react'
import i18next from 'i18next'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { checkIsActive } from '@/components/layout/lib/url-utils'
import type { NavGroup } from '@/components/layout/types'
import {
  parseSidebarModulesAdmin,
  serializeSidebarModulesAdmin,
} from '@/features/system-settings/maintenance/config'
import en from '@/i18n/locales/en.json'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { useSidebarConfig } from '../use-sidebar-config'
import { useSidebarData } from '../use-sidebar-data'

beforeEach(() => {
  i18next.addResourceBundle('en', 'translation', en.translation)
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useAuthStore.getState().auth.reset()
})

function sidebarItems(navGroups: NavGroup[]) {
  return navGroups.flatMap((group) =>
    group.items.flatMap((item) =>
      'items' in item && item.items ? item.items : [item]
    )
  )
}

function sidebarFor(
  admin?: object,
  user?: object,
  canConfigure = true,
  role = ROLE.SUPER_ADMIN
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], {
    SidebarModulesAdmin: admin ? JSON.stringify(admin) : '',
  })
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'alice',
    role,
    permissions: { sidebar_settings: canConfigure },
    sidebar_modules: user ? JSON.stringify(user) : '',
  })
  function Wrapper(props: { children: ReactNode }) {
    return (
      <QueryClientProvider client={client}>
        {props.children}
      </QueryClientProvider>
    )
  }
  const result = renderHook(
    () => useSidebarConfig(useSidebarData().navGroups),
    { wrapper: Wrapper }
  )
  return result
}

describe('security sidebar visibility', () => {
  it('old configurations show Security & Access immediately after Profile and keep API Keys', () => {
    const { result } = sidebarFor(
      { personal: { enabled: true, personal: true, topup: true } },
      { personal: { enabled: true, personal: true } }
    )
    expect(
      result.current
        .find((group) => group.id === 'personal')
        ?.items.map((item) => item.title)
    ).toEqual(['Wallet', 'Profile', 'Security & Access'])
    expect(
      result.current
        .flatMap((group) => group.items)
        .some((item) => item.title === 'API Keys')
    ).toBe(true)
  })
  it.each([
    [{ personal: { enabled: true, security: false } }, undefined],
    [{ personal: { enabled: false } }, { personal: { security: true } }],
    [undefined, { personal: { enabled: true, security: false } }],
    [undefined, { personal: { enabled: false } }],
  ])(
    'admin or user disablement hides Security & Access (%j, %j)',
    (admin, user) => {
      const { result } = sidebarFor(admin, user)
      expect(
        result.current
          .flatMap((group) => group.items)
          .some((item) => item.title === 'Security & Access')
      ).toBe(false)
    }
  )
  it('users without sidebar configuration permission retain the admin view', () => {
    const { result } = sidebarFor(
      undefined,
      { personal: { security: false } },
      false
    )
    expect(
      result.current
        .flatMap((group) => group.items)
        .some((item) => item.title === 'Security & Access')
    ).toBe(true)
  })
})

describe('audit log sidebar entry', () => {
  it('admin settings default Audit Logs to visible and preserve its independent toggle when saved', () => {
    const config = parseSidebarModulesAdmin(
      '{"console":{"enabled":true,"log":true}}'
    )
    expect(config.console.audit).toBe(true)
    config.console.audit = false
    const saved = parseSidebarModulesAdmin(serializeSidebarModulesAdmin(config))
    const { result } = sidebarFor(saved)
    const titles = sidebarItems(result.current).map((item) => item.title)
    expect(titles).not.toContain('Audit Logs')
    expect(titles).toContain('Usage Logs')
  })

  it('legacy configurations show a separate Audit Logs link immediately after Usage Logs', () => {
    const { result } = sidebarFor(
      { console: { enabled: true, log: true } },
      { console: { enabled: true, log: true } }
    )
    const items =
      result.current.find((group) => group.id === 'general')?.items ?? []
    const usageIndex = items.findIndex((item) => item.title === 'Usage Logs')
    expect(items[usageIndex + 1]).toMatchObject({
      title: 'Audit Logs',
      url: '/usage-logs/audit',
    })
    const selected = items.filter((item) =>
      checkIsActive('/usage-logs/audit', item)
    )
    expect(selected.map((item) => item.title)).toEqual(['Audit Logs'])
  })

  it.each([
    [{ console: { enabled: true, audit: false } }, undefined],
    [{ console: { enabled: false } }, { console: { audit: true } }],
    [undefined, { console: { enabled: true, audit: false } }],
    [undefined, { console: { enabled: false } }],
  ])(
    'admin and personal visibility rules can hide Audit Logs (%j, %j)',
    (admin, user) => {
      const { result } = sidebarFor(admin, user)
      expect(
        result.current
          .flatMap((group) => group.items)
          .some((item) => item.title === 'Audit Logs')
      ).toBe(false)
    }
  )

  it('hiding Usage Logs does not hide the independently configured Audit Logs entry', () => {
    const { result } = sidebarFor({ console: { enabled: true, log: false } })
    const titles = sidebarItems(result.current).map((item) => item.title)
    expect(titles).not.toContain('Usage Logs')
    expect(titles).toContain('Audit Logs')
  })
})

describe('user hook sidebar entry', () => {
  it('shows User Hook under the console by default', () => {
    const { result } = sidebarFor()
    const general = result.current.find((group) => group.id === 'general')
    expect(general?.items.map((item) => item.title)).toContain('User Hook')
    expect(
      general?.items.find((item) => item.title === 'User Hook')
    ).toHaveProperty('url', '/user-hooks')
  })

  it.each([
    [{ console: { enabled: true, userHook: false } }, undefined],
    [{ console: { enabled: false, userHook: true } }, undefined],
    [undefined, { console: { enabled: true, userHook: false } }],
  ])('admin or user disablement hides User Hook (%j, %j)', (admin, user) => {
    const { result } = sidebarFor(admin, user)
    expect(
      result.current
        .flatMap((group) => group.items)
        .some((item) => item.title === 'User Hook')
    ).toBe(false)
  })
})

describe('Hook sidebar entries', () => {
  it.each([
    [undefined, true],
    [{ admin: { enabled: false, setting: true } }, false],
  ])(
    'defaults a legacy Hook setting to the Root Admin group (%j)',
    (admin, visible) => {
      const { result } = sidebarFor(admin)
      expect(
        sidebarItems(result.current).some(
          (item) => item.title === 'Gateway Hook'
        )
      ).toBe(visible)
    }
  )

  it('shows User Hook and Gateway Hook for legacy configurations', () => {
    const { result } = sidebarFor(
      {
        console: { enabled: true, log: true },
        admin: { enabled: true, setting: true },
      },
      {
        console: { enabled: true, log: true },
        admin: { enabled: true, setting: true },
      }
    )
    const items = sidebarItems(result.current)
    expect(items).toContainEqual(
      expect.objectContaining({ title: 'User Hook', url: '/user-hooks' })
    )
    expect(items).toContainEqual(
      expect.objectContaining({
        title: 'Gateway Hook',
        url: '/system-settings/hooks/user-hooks',
      })
    )
  })

  it.each([
    [{ console: { enabled: true, userHook: false } }, undefined],
    [{ console: { enabled: false } }, { console: { userHook: true } }],
    [undefined, { console: { enabled: true, userHook: false } }],
  ])('hides User Hook from admin and user settings (%j, %j)', (admin, user) => {
    const { result } = sidebarFor(admin, user)
    expect(
      sidebarItems(result.current).some((item) => item.title === 'User Hook')
    ).toBe(false)
  })

  it.each([
    [{ admin: { enabled: true, hook: false } }, undefined],
    [{ admin: { enabled: false } }, { admin: { hook: true } }],
    [undefined, { admin: { enabled: true, hook: false } }],
  ])(
    'hides Gateway Hook from admin and user settings (%j, %j)',
    (admin, user) => {
      const { result } = sidebarFor(admin, user)
      expect(
        sidebarItems(result.current).some(
          (item) => item.title === 'Gateway Hook'
        )
      ).toBe(false)
    }
  )
})
