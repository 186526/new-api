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
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { buttonVariants } from '@/components/ui/button'

import { SettingsPage } from '../components/settings-page'
import { defaultAdminHookSettings } from './defaults'
import { hookSettingsRegistry } from './section-registry'

export function HookSettings() {
  const { t } = useTranslation()

  return (
    <SettingsPage
      routePath='/_authenticated/system-settings/hooks/$section'
      defaultSettings={defaultAdminHookSettings}
      defaultSection={hookSettingsRegistry.defaultSection}
      getSectionContent={(activeSection, settings) => {
        const section = activeSection === 'scripts' ? 'user-hooks' : 'scripts'
        return (
          <>
            <Link
              to='/system-settings/hooks/$section'
              params={{ section }}
              className={buttonVariants({
                variant: 'outline',
                size: 'sm',
                className: 'self-start',
              })}
            >
              {t(hookSettingsRegistry.getSectionMeta(section).titleKey)}
            </Link>
            {hookSettingsRegistry.getSectionContent(activeSection, settings)}
          </>
        )
      }}
      getSectionMeta={hookSettingsRegistry.getSectionMeta}
    />
  )
}
