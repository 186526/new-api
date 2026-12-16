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

import { CHANNEL_TYPE_CODEX } from '../constants'
import type { ChannelFormBaseValues } from './channel-form-fields'
import {
  addRequiredIssue,
  isAntigravityCredential,
  isCodexCredential,
  isVertexJsonKey,
} from './channel-form-values'

/** Codex, Antigravity and Vertex AI each accept one key format only. */
export function refineCredentialFormat(
  data: ChannelFormBaseValues,
  ctx: z.RefinementCtx
): void {
  if (data.type === CHANNEL_TYPE_CODEX) {
    if (data.multi_key_mode && data.multi_key_mode !== 'single') {
      addRequiredIssue(
        ctx,
        'multi_key_mode',
        'Codex channels do not support batch creation'
      )
    }
    if (data.key?.trim() && !isCodexCredential(data.key)) {
      addRequiredIssue(
        ctx,
        'key',
        'Codex credential must be a JSON object with access_token and account_id'
      )
    }
  }

  if (data.type === 64) {
    if (data.multi_key_mode && data.multi_key_mode !== 'single') {
      addRequiredIssue(
        ctx,
        'multi_key_mode',
        'Antigravity channels do not support batch creation'
      )
    }
    if (data.key?.trim() && !isAntigravityCredential(data.key)) {
      addRequiredIssue(
        ctx,
        'key',
        'Antigravity credential must be a JSON object with refresh_token'
      )
    }
  }

  if (
    data.type === 41 &&
    data.vertex_key_type === 'json' &&
    data.key?.trim() &&
    !isVertexJsonKey(data.key)
  ) {
    addRequiredIssue(
      ctx,
      'key',
      'Vertex AI service account key must be valid JSON'
    )
  }

  if (
    data.type === 41 &&
    data.vertex_key_type === 'api_key' &&
    data.multi_key_mode &&
    data.multi_key_mode !== 'single'
  ) {
    addRequiredIssue(
      ctx,
      'multi_key_mode',
      'Vertex AI API Key mode does not support batch creation'
    )
  }
}
