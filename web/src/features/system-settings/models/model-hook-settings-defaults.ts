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
export type ModelHookSettingsDefaults = {
  'global.effort_tail_model_ids': string
  'global.text_tool_call_recovery': string
  'general_setting.stream_repeat_detection': boolean
  'websearch_setting.local_fetch_user_agent': string
}

export const MODEL_HOOK_DEFAULTS: ModelHookSettingsDefaults = {
  'global.effort_tail_model_ids': '[]',
  'global.text_tool_call_recovery': '{"enabled":false,"all_channels":true}',
  'general_setting.stream_repeat_detection': false,
  'websearch_setting.local_fetch_user_agent': '',
}
