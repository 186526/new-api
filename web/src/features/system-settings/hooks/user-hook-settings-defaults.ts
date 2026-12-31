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
export type UserHookSettingsDefaults = {
  'user_hook.enabled': boolean
  'user_hook.max_scripts_per_user': number
  'user_hook.max_script_bytes': number
  'user_hook.timeout_ms': number
  'user_hook.allow_model_rewrite': boolean
  'user_hook.allow_respond': boolean
  'user_hook.allow_routing_hints': boolean
  'user_hook.allow_search': boolean
  'user_hook.allow_fetch': boolean
  'user_hook.allow_safeguard': boolean
  'user_hook.allow_decide': boolean
  'user_hook.allowed_groups': string[]
}

export const USER_HOOK_SETTINGS_DEFAULTS: UserHookSettingsDefaults = {
  'user_hook.enabled': false,
  'user_hook.max_scripts_per_user': 10,
  'user_hook.max_script_bytes': 32768,
  'user_hook.timeout_ms': 100,
  'user_hook.allow_model_rewrite': false,
  'user_hook.allow_respond': true,
  'user_hook.allow_routing_hints': false,
  'user_hook.allow_search': false,
  'user_hook.allow_fetch': false,
  'user_hook.allow_safeguard': false,
  'user_hook.allow_decide': false,
  'user_hook.allowed_groups': [],
}
