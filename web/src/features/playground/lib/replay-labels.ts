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
import type { TFunction } from 'i18next'

export function replayFailure(t: TFunction, code: string): string {
  switch (code) {
    case 'unsupported_channel':
      return t('Unsupported channel')
    case 'channel_unavailable':
      return t('Channel unavailable')
    case 'upstream_unavailable':
      return t('Upstream unavailable')
    case 'upstream_status':
    case 'upstream_failed':
      return t('Upstream error')
    case 'budget_exceeded':
    case 'budget_unavailable':
      return t('Replay budget unavailable')
    case 'baseline_missing':
    case 'baseline_unavailable':
      return t('Baseline unavailable')
    case 'baseline_conversion_failed':
    case 'conversion_failed':
    case 'stream_conversion_failed':
      return t('Replay conversion failed')
    case 'input_limit':
      return t('Request too large')
    case 'stream_limit':
      return t('Response too large')
    case 'terminal_missing':
      return t('Missing terminal event')
    case 'invalid_response':
      return t('Invalid response')
    case 'invalid_usage':
      return t('Invalid usage')
    case 'price_unavailable':
      return t('Price unavailable')
    case 'storage_failed':
      return t('Replay storage unavailable')
    case 'timeout':
      return t('Task timed out')
    default:
      return t('Request failed')
  }
}

export function replayTerminal(t: TFunction, terminal: string): string {
  switch (terminal) {
    case 'complete':
    case 'completed':
      return t('Completed')
    case 'filtered':
      return t('Content filtered')
    case 'cancelled':
      return t('Cancelled')
    case 'limit':
      return t('Limit Reached')
    case 'tool_call':
      return t('Tool calls')
    case 'failed':
      return t('Failed')
    case 'missing':
      return t('Missing terminal event')
    default:
      return t('No data')
  }
}
