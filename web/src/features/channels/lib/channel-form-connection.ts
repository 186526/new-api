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
import type { z } from 'zod'

import {
  CHANNEL_TYPE_SYSTEM_ONE_COMPATIBLE,
  CHANNEL_TYPE_NEW_API,
  CHANNEL_TYPE_SGLANG,
  CHANNEL_TYPE_TASK_PLUGIN,
  CHANNEL_TYPE_VLLM,
} from '../constants'
import {
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  advancedCustomConfigUsesRelativeUpstreamPath,
  hasValidAdvancedCustomModelListRoute,
  parseAdvancedCustomConfig,
  validateAdvancedCustomConfig,
} from './advanced-custom'
import type { ChannelFormBaseValues } from './channel-form-fields'
import { addRequiredIssue } from './channel-form-values'

/** The upstream address each channel family needs before it can relay. */
export function refineConnectionRequirements(
  data: ChannelFormBaseValues,
  ctx: z.RefinementCtx
): void {
  const requiresEndpoint =
    data.type === CHANNEL_TYPE_SYSTEM_ONE_COMPATIBLE &&
    ['', 'dynamo', 'foundry'].includes(data.decision?.provider ?? '')
  if (
    (requiresEndpoint ||
      [
        3,
        8,
        36,
        45,
        CHANNEL_TYPE_NEW_API,
        CHANNEL_TYPE_TASK_PLUGIN,
        CHANNEL_TYPE_VLLM,
        CHANNEL_TYPE_SGLANG,
      ].includes(data.type)) &&
    !data.base_url?.trim()
  ) {
    addRequiredIssue(
      ctx,
      'base_url',
      'Base URL is required for this channel type'
    )
  }
  if (data.type === CHANNEL_TYPE_TASK_PLUGIN && !data.task_plugin_key?.trim()) {
    addRequiredIssue(ctx, 'task_plugin_key', 'Task plugin is required')
  }

  if (data.type === CHANNEL_TYPE_ADVANCED_CUSTOM) {
    const advancedCustomConfig = parseAdvancedCustomConfig(data.advanced_custom)
    const advancedCustomError =
      validateAdvancedCustomConfig(advancedCustomConfig)
    if (advancedCustomError) {
      addRequiredIssue(ctx, 'advanced_custom', advancedCustomError.message)
    }
    if (
      advancedCustomConfigUsesRelativeUpstreamPath(advancedCustomConfig) &&
      !data.base_url?.trim()
    ) {
      addRequiredIssue(
        ctx,
        'base_url',
        'Base URL is required when an advanced route uses an upstream path'
      )
    }
    if (
      data.upstream_model_update_check_enabled === true &&
      !hasValidAdvancedCustomModelListRoute(advancedCustomConfig)
    ) {
      addRequiredIssue(
        ctx,
        'upstream_model_update_check_enabled',
        'OpenAI Models route is required to enable upstream model checks'
      )
    }
  }

  if ([3, 18, 21, 39, 41, 49].includes(data.type) && !data.other?.trim()) {
    addRequiredIssue(
      ctx,
      'other',
      'This channel type requires additional configuration'
    )
  }
}
