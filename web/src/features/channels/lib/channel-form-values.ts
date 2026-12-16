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
import { z } from 'zod'

const SUPPORTED_PROXY_PROTOCOLS = new Set([
  'http:',
  'https:',
  'socks5:',
  'socks5h:',
])

export function isOptionalProxyURL(value: string | undefined): boolean {
  const trimmedValue = value?.trim() || ''
  if (!trimmedValue) return true

  const schemeSeparatorIndex = trimmedValue.indexOf('://')
  if (schemeSeparatorIndex <= 0) return false

  const authorityAndSuffix = trimmedValue.slice(schemeSeparatorIndex + 3)
  const suffixIndex = authorityAndSuffix.search(/[/?#]/)
  if (suffixIndex >= 0 && authorityAndSuffix.slice(suffixIndex) !== '/') {
    return false
  }

  try {
    const parsedURL = new URL(trimmedValue)
    return (
      SUPPORTED_PROXY_PROTOCOLS.has(parsedURL.protocol) &&
      Boolean(parsedURL.hostname) &&
      parsedURL.port !== '0'
    )
  } catch {
    return false
  }
}

export const HTTP_PROTOCOL_AUTO = 'auto'
export const HTTP_PROTOCOL_HTTP1 = 'http1'
export const MAX_HTTP2_CONNECTION_SHARDS = 8
export const MAX_RESPONSE_HEADER_TIMEOUT_SECONDS = 3600

export function normalizeHttpProtocol(
  value: string | undefined | null
): 'auto' | 'http1' {
  const normalized = String(value || '')
    .trim()
    .toLowerCase()
  if (normalized === HTTP_PROTOCOL_HTTP1) {
    return HTTP_PROTOCOL_HTTP1
  }
  return HTTP_PROTOCOL_AUTO
}

export function normalizeHttp2ConnectionShards(
  value: number | undefined | null
): number {
  if (value == null || Number.isNaN(value) || value === 0) {
    return 1
  }
  if (value < 1) {
    return 1
  }
  if (value > MAX_HTTP2_CONNECTION_SHARDS) {
    return MAX_HTTP2_CONNECTION_SHARDS
  }
  return value
}

function parseOptionalJson(value: string | undefined): unknown {
  if (!value?.trim()) return undefined
  return JSON.parse(value)
}

export type WebSearchProvider = 'antigravity' | 'deepseek' | 'exa' | 'local'

export function readWebSearchProvider(
  value: unknown
): WebSearchProvider | undefined {
  const normalized = String(value ?? '')
    .trim()
    .toLowerCase()
  if (
    normalized === 'antigravity' ||
    normalized === 'deepseek' ||
    normalized === 'exa' ||
    normalized === 'local'
  ) {
    return normalized
  }
  return undefined
}

/** Reads a stored TTL; an absent or non-numeric value means "use the default". */
export function readOptionalInteger(value: unknown): number | undefined {
  if (typeof value !== 'number' || !Number.isInteger(value)) return undefined
  return value
}

/** Reads a stored monthly amount; an absent, non-numeric or negative value means none. */
export function readOptionalAmount(value: unknown): number | undefined {
  if (typeof value !== 'number' || !Number.isFinite(value) || value <= 0) {
    return undefined
  }
  return value
}

/** Reads a stored image limit; an absent, non-numeric or negative value means unlimited. */
export function readChannelImageLimit(value: unknown): number | undefined {
  if (typeof value !== 'number' || !Number.isInteger(value) || value <= 0) {
    return undefined
  }
  return value
}

export type AntigravityImpersonationLevel = 0 | 1 | 2 | 3

/** Reads the stored impersonation level; anything outside 0-3 reads as 0. */
export function readAntigravityImpersonationLevel(
  value: unknown
): AntigravityImpersonationLevel {
  if (value === 1 || value === 2 || value === 3) return value
  return 0
}

export type MistralBillingLedger = 'auto' | 'vibe' | 'api'

/**
 * Reads the stored ledger. A channel saved before the setting existed carries
 * only the older switch, which the backend still honours: off means the API
 * allowance, otherwise the Vibe one. Auto is the new default and starts on Vibe
 * as well, so the older value maps onto it without changing behaviour.
 */
export function readMistralBillingLedger(
  value: unknown,
  vibeAttribution: unknown
): MistralBillingLedger {
  const normalized = String(value ?? '')
    .trim()
    .toLowerCase()
  if (normalized === 'auto' || normalized === 'vibe' || normalized === 'api') {
    return normalized
  }
  return vibeAttribution === false ? 'api' : 'auto'
}

export type MistralAffinityMode = 'token' | 'session'

/** Reads the stored affinity mode; an absent or unknown value means unset, which routes by token. */
export function readMistralAffinityMode(
  value: unknown
): MistralAffinityMode | undefined {
  const normalized = String(value ?? '')
    .trim()
    .toLowerCase()
  if (normalized === 'token' || normalized === 'session') {
    return normalized
  }
  return undefined
}

export function isJsonObjectValue(
  value: unknown
): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

export function isOptionalJsonObject(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    return parsed === undefined || isJsonObjectValue(parsed)
  } catch {
    return false
  }
}

export function isOptionalModelMapping(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (!isJsonObjectValue(parsed)) return false
    return Object.values(parsed).every((item) => typeof item === 'string')
  } catch {
    return false
  }
}

export function isOptionalStatusCodeMapping(
  value: string | undefined
): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (!isJsonObjectValue(parsed)) return false
    return Object.entries(parsed).every(([from, to]) => {
      const fromCode = Number(from)
      const toCode = Number(to)
      return (
        Number.isInteger(fromCode) &&
        Number.isInteger(toCode) &&
        fromCode >= 100 &&
        fromCode <= 599 &&
        toCode >= 100 &&
        toCode <= 599
      )
    })
  } catch {
    return false
  }
}

export function isCodexCredential(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    return (
      isJsonObjectValue(parsed) &&
      typeof parsed.access_token === 'string' &&
      parsed.access_token.trim().length > 0 &&
      typeof parsed.account_id === 'string' &&
      parsed.account_id.trim().length > 0
    )
  } catch {
    return false
  }
}

export function isAntigravityCredential(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    return (
      isJsonObjectValue(parsed) &&
      typeof parsed.refresh_token === 'string' &&
      parsed.refresh_token.trim().length > 0
    )
  } catch {
    return false
  }
}

export function isVertexJsonKey(value: string | undefined): boolean {
  try {
    const parsed = parseOptionalJson(value)
    if (parsed === undefined) return true
    if (Array.isArray(parsed)) {
      return parsed.every((item) => isJsonObjectValue(item))
    }
    return isJsonObjectValue(parsed)
  } catch {
    return false
  }
}

export function addRequiredIssue(
  ctx: z.RefinementCtx,
  path: string,
  message: string
): void {
  ctx.addIssue({
    code: z.ZodIssueCode.custom,
    path: [path],
    message,
  })
}
