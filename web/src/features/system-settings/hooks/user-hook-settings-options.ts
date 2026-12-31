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
import type { UpdateOptionRequest } from '../types'
import type { UserHookSettingsDefaults } from './user-hook-settings-defaults'
import type { UserHookSettingsValues } from './user-hook-settings-schema'

const VALUE_KEYS: Array<{
  field: Exclude<keyof UserHookSettingsValues, 'allowedGroups'>
  key: Exclude<keyof UserHookSettingsDefaults, 'user_hook.allowed_groups'>
}> = [
  { field: 'enabled', key: 'user_hook.enabled' },
  { field: 'maxScriptsPerUser', key: 'user_hook.max_scripts_per_user' },
  { field: 'maxScriptBytes', key: 'user_hook.max_script_bytes' },
  { field: 'timeoutMs', key: 'user_hook.timeout_ms' },
  { field: 'allowModelRewrite', key: 'user_hook.allow_model_rewrite' },
  { field: 'allowRespond', key: 'user_hook.allow_respond' },
  { field: 'allowRoutingHints', key: 'user_hook.allow_routing_hints' },
  { field: 'allowSearch', key: 'user_hook.allow_search' },
  { field: 'allowFetch', key: 'user_hook.allow_fetch' },
  { field: 'allowSafeguard', key: 'user_hook.allow_safeguard' },
  { field: 'allowDecide', key: 'user_hook.allow_decide' },
]

export function userHookFormValues(
  defaults: UserHookSettingsDefaults
): UserHookSettingsValues {
  return {
    enabled: defaults['user_hook.enabled'],
    maxScriptsPerUser: defaults['user_hook.max_scripts_per_user'],
    maxScriptBytes: defaults['user_hook.max_script_bytes'],
    timeoutMs: defaults['user_hook.timeout_ms'],
    allowModelRewrite: defaults['user_hook.allow_model_rewrite'],
    allowRespond: defaults['user_hook.allow_respond'],
    allowRoutingHints: defaults['user_hook.allow_routing_hints'],
    allowSearch: defaults['user_hook.allow_search'],
    allowFetch: defaults['user_hook.allow_fetch'],
    allowSafeguard: defaults['user_hook.allow_safeguard'],
    allowDecide: defaults['user_hook.allow_decide'],
    allowedGroups: defaults['user_hook.allowed_groups'],
  }
}

function sameStringList(left: string[], right: string[]) {
  return (
    left.length === right.length &&
    left.every((value, index) => value === right[index])
  )
}

export function userHookOptionUpdates(
  defaults: UserHookSettingsDefaults,
  values: UserHookSettingsValues
): UpdateOptionRequest[] {
  const initial = userHookFormValues(defaults)
  const updates: UpdateOptionRequest[] = VALUE_KEYS.flatMap(
    ({ field, key }) => {
      const value = values[field]
      return value === initial[field] ? [] : [{ key, value }]
    }
  )
  if (!sameStringList(initial.allowedGroups, values.allowedGroups)) {
    updates.push({
      key: 'user_hook.allowed_groups',
      value: JSON.stringify(values.allowedGroups),
    })
  }
  return updates
}
