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
import { createSectionRegistry } from '../utils/section-registry'
import { AdminHookScriptsSection } from './components/admin-hook-scripts-section'
import { UserHookSettingsCard } from './components/user-hook-settings-card'
import type { AdminHookSettings } from './defaults'

function userHookDefaults(settings: AdminHookSettings) {
  return {
    'user_hook.enabled': settings['user_hook.enabled'],
    'user_hook.max_scripts_per_user':
      settings['user_hook.max_scripts_per_user'],
    'user_hook.max_script_bytes': settings['user_hook.max_script_bytes'],
    'user_hook.timeout_ms': settings['user_hook.timeout_ms'],
    'user_hook.allow_model_rewrite': settings['user_hook.allow_model_rewrite'],
    'user_hook.allow_respond': settings['user_hook.allow_respond'],
    'user_hook.allow_routing_hints': settings['user_hook.allow_routing_hints'],
    'user_hook.allow_search': settings['user_hook.allow_search'],
    'user_hook.allow_fetch': settings['user_hook.allow_fetch'],
    'user_hook.allow_safeguard': settings['user_hook.allow_safeguard'],
    'user_hook.allow_decide': settings['user_hook.allow_decide'],
    'user_hook.allowed_groups': settings['user_hook.allowed_groups'],
  }
}

const hookSections = [
  {
    id: 'user-hooks',
    titleKey: 'User Hook',
    build: (settings: AdminHookSettings) => (
      <UserHookSettingsCard defaultValues={userHookDefaults(settings)} />
    ),
  },
  {
    id: 'scripts',
    titleKey: 'Hook scripts',
    build: (settings: AdminHookSettings) => (
      <AdminHookScriptsSection
        defaultValues={{ 'global.hookjs': settings['global.hookjs'] }}
      />
    ),
  },
] as const

type HookSectionId = (typeof hookSections)[number]['id']
const registry = createSectionRegistry<HookSectionId, AdminHookSettings>({
  sections: hookSections,
  defaultSection: 'user-hooks',
  basePath: '/system-settings/hooks',
  urlStyle: 'path',
})

export const hookSettingsRegistry = {
  sectionIds: registry.sectionIds,
  defaultSection: registry.defaultSection,
  getSectionNavItems: registry.getSectionNavItems,
  getSectionContent: registry.getSectionContent,
  getSectionMeta: registry.getSectionMeta,
}
