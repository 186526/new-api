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
  CHANNEL_TYPE_CODEX,
  TOOLS_FETCH_MODEL,
  TOOLS_SEARCH_MODEL,
} from '../constants'
import type { ChannelFormBaseValues } from './channel-form-fields'
import { addRequiredIssue } from './channel-form-values'
import { parseModelsString } from './model-mapping-validation'
import {
  CODEX_SEARCH_MAPPING_REQUIRED,
  getChannelToolAvailability,
  validToolModelMapping,
  type ChannelToolCatalog,
} from './websearch-setting'

/**
 * A channel that offers a hosted search or fetch tool must name the upstream
 * model behind it, because the relay forwards the call to that model.
 */
export function refineToolModelMapping(
  data: ChannelFormBaseValues,
  ctx: z.RefinementCtx,
  catalog?: ChannelToolCatalog
): void {
  const availability = getChannelToolAvailability(
    data.type,
    catalog,
    data.websearch_provider
  )
  const models = parseModelsString(data.models)
  const mapping = data.model_mapping ?? ''
  if (
    availability.requiresSearchMapping &&
    models.includes(TOOLS_SEARCH_MODEL) &&
    !validToolModelMapping(mapping, TOOLS_SEARCH_MODEL)
  ) {
    const message =
      data.type === CHANNEL_TYPE_CODEX
        ? CODEX_SEARCH_MAPPING_REQUIRED
        : 'Enter a valid upstream search model.'
    addRequiredIssue(ctx, 'model_mapping', message)
  }
  if (
    availability.requiresFetchMapping &&
    models.includes(TOOLS_FETCH_MODEL) &&
    !validToolModelMapping(mapping, TOOLS_FETCH_MODEL)
  ) {
    addRequiredIssue(
      ctx,
      'model_mapping',
      'Enter a valid upstream fetch model.'
    )
  }
}
