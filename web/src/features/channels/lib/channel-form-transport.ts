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

import { ERROR_MESSAGES } from '../constants'
import type { ChannelFormBaseValues } from './channel-form-fields'
import {
  addRequiredIssue,
  HTTP_PROTOCOL_HTTP1,
  MAX_HTTP2_CONNECTION_SHARDS,
  MAX_RESPONSE_HEADER_TIMEOUT_SECONDS,
  normalizeHttpProtocol,
} from './channel-form-values'

/** Bounds on the upstream connection and the headers it may take to arrive. */
export function refineTransportLimits(
  data: ChannelFormBaseValues,
  ctx: z.RefinementCtx
): void {
  const protocol = normalizeHttpProtocol(data.http_protocol)
  const shards = data.http2_connection_shards ?? 1
  if (shards < 1 || shards > MAX_HTTP2_CONNECTION_SHARDS) {
    addRequiredIssue(
      ctx,
      'http2_connection_shards',
      ERROR_MESSAGES.INVALID_HTTP2_CONNECTION_SHARDS
    )
  }
  if (protocol === HTTP_PROTOCOL_HTTP1 && shards > 1) {
    addRequiredIssue(
      ctx,
      'http2_connection_shards',
      ERROR_MESSAGES.INVALID_HTTP1_WITH_SHARDS
    )
  }
  const headerTimeout = data.response_header_timeout_seconds
  if (
    headerTimeout !== undefined &&
    (!Number.isInteger(headerTimeout) ||
      headerTimeout < 0 ||
      headerTimeout > MAX_RESPONSE_HEADER_TIMEOUT_SECONDS)
  ) {
    addRequiredIssue(
      ctx,
      'response_header_timeout_seconds',
      ERROR_MESSAGES.INVALID_RESPONSE_HEADER_TIMEOUT
    )
  }
  const retryHeaderTimeout = data.response_header_timeout_retry_seconds
  if (
    retryHeaderTimeout !== undefined &&
    (!Number.isInteger(retryHeaderTimeout) ||
      retryHeaderTimeout < 0 ||
      retryHeaderTimeout > MAX_RESPONSE_HEADER_TIMEOUT_SECONDS)
  ) {
    addRequiredIssue(
      ctx,
      'response_header_timeout_retry_seconds',
      ERROR_MESSAGES.INVALID_RESPONSE_HEADER_TIMEOUT
    )
  }
  const maxImages = data.max_images_per_request
  if (
    maxImages !== undefined &&
    (!Number.isInteger(maxImages) || maxImages < 0)
  ) {
    addRequiredIssue(
      ctx,
      'max_images_per_request',
      ERROR_MESSAGES.INVALID_MAX_IMAGES_PER_REQUEST
    )
  }
}
