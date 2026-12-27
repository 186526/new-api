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
import { render, screen } from '@testing-library/react'
import type { ReactNode } from 'react'
import { expect, it, vi } from 'vitest'

import { Profile } from '..'

vi.mock('../hooks', () => ({
  useProfile: () => ({
    profile: null,
    loading: false,
    refreshProfile: vi.fn(),
  }),
}))
vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: undefined }),
}))
vi.mock('@/stores/auth-store', () => ({
  useAuthStore: (selector: (state: unknown) => unknown) =>
    selector({
      auth: { user: { role: 1, permissions: { sidebar_settings: true } } },
    }),
}))
vi.mock('@/components/page-transition', () => ({
  CardStaggerContainer: (props: { children: ReactNode }) => (
    <div>{props.children}</div>
  ),
  CardStaggerItem: (props: { children: ReactNode }) => (
    <div>{props.children}</div>
  ),
}))
vi.mock('../components/profile-header', () => ({
  ProfileHeader: () => <h1>Profile header</h1>,
}))
vi.mock('../components/profile-settings-card', () => ({
  ProfileSettingsCard: () => <p>Profile settings</p>,
}))
vi.mock('../components/language-preferences-card', () => ({
  LanguagePreferencesCard: () => <p>Language preferences</p>,
}))
vi.mock('../components/sidebar-modules-card', () => ({
  SidebarModulesCard: () => <p>Sidebar modules</p>,
}))

it('keeps Hook scripts out of the profile page', () => {
  render(<Profile />)

  expect(screen.getByText('Profile settings')).toBeVisible()
  expect(screen.getByText('Language preferences')).toBeVisible()
  expect(screen.queryByText('Hook scripts')).not.toBeInTheDocument()
  expect(screen.queryByText('No scripts yet')).not.toBeInTheDocument()
})
