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
export type SafeguardClassifierDefaults = {
  'safeguard_setting.enabled': boolean
  'safeguard_setting.backend': string
  'safeguard_setting.fallback_to_llm': boolean
  'safeguard_setting.sysone_model': string
  'safeguard_setting.sysone_group': string
  'safeguard_setting.llm_model': string
  'safeguard_setting.llm_group': string
  /** The single pair stored before the backends split; read only. */
  'safeguard_setting.model': string
  'safeguard_setting.group': string
  'safeguard_setting.timeout_seconds': number
  'safeguard_setting.auto_timeout_seconds': number
  'safeguard_setting.auto_rate_per_min': number
  'safeguard_setting.max_tokens': number
  'safeguard_setting.prompt': string
  'safeguard_setting.transcript_chars': number
  'safeguard_setting.entry_chars': number
  'safeguard_setting.tool_result_chars': number
  'safeguard_setting.flagged_action': string
}

const DEFAULTS: SafeguardClassifierDefaults = {
  'safeguard_setting.enabled': false,
  'safeguard_setting.backend': 'systemone',
  'safeguard_setting.fallback_to_llm': false,
  'safeguard_setting.sysone_model': '',
  'safeguard_setting.sysone_group': '',
  'safeguard_setting.llm_model': '',
  'safeguard_setting.llm_group': '',
  'safeguard_setting.model': '',
  'safeguard_setting.group': '',
  'safeguard_setting.timeout_seconds': 30,
  'safeguard_setting.auto_timeout_seconds': 5,
  'safeguard_setting.auto_rate_per_min': 20,
  'safeguard_setting.max_tokens': 4096,
  'safeguard_setting.prompt': '',
  'safeguard_setting.transcript_chars': 24000,
  'safeguard_setting.entry_chars': 2000,
  'safeguard_setting.tool_result_chars': 500,
  'safeguard_setting.flagged_action': 'annotate',
}

export function safeguardClassifierDefaults(): SafeguardClassifierDefaults {
  return { ...DEFAULTS }
}
