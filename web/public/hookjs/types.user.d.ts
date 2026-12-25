// A minimal request Hook: pass an untouched request through the gateway.
// function requestHook(input) { return { action: 'pass' } }

type HookProtocol =
  | 'openai_chat'
  | 'openai_responses'
  | 'claude_messages'
  | 'gemini'
  | 'systemone'

/** Read-only facts about the request the gateway selected this script for. */
interface HookInfo {
  /** Model named by the incoming request. */
  model: string
  /** Group the request used to select a channel. */
  group: string
  /** Numeric ID of the API key that paid for the request. */
  token_id?: number
  /** Group the API key belongs to. */
  token_group?: string
  /** Display name of the API key. */
  token_name?: string
  /** Request path, such as /v1/chat/completions. */
  path: string
  /** HTTP method of the request. */
  method: string
  /** Whether the client asked for a streamed answer. */
  stream: boolean
  /** Whether the request was sent through the dashboard playground. */
  is_playground: boolean
  /** Whether the request declared at least one tool. */
  has_tools: boolean
  /** Total number of characters in the conversation text. */
  context_chars: number
  /** Wire protocol selected by the route. */
  protocol: HookProtocol
  /** Whether the request carried at least one image. */
  has_images: boolean
  /** Whether the request carried audio input. */
  has_audio: boolean
  /** Declared tool names, at most 32 names of at most 128 characters each. */
  tool_names?: string[]
}

type HookHeaders = Record<string, string[]>

/** A request policy override, applied to this attempt only. */
interface HookPolicy {
  /** Force or skip the tool-call safety check. */
  safeguard?: 'force' | 'skip'
  /** Retry count, capped from 0 through 3. */
  max_retries?: number
  /** Accepted in the range 5000 through 300000; the relay does not apply it yet. */
  timeout_ms?: number
}

interface RequestHookInput {
  /** Request headers, with each value kept as a list. */
  headers: HookHeaders
  /** Parsed JSON request body. */
  body: unknown
  info: HookInfo
}

interface RequestHookResult {
  /** Omitted means pass. */
  action?: 'pass' | 'rewrite' | 'reject' | 'respond'
  /** Rejection text sent to the client. */
  message?: string
  /** Rejection status for reject. */
  status_code?: 400 | 403 | 422 | 429
  /**
   * A full replacement JSON body for rewrite. A respond body is a complete
   * protocol answer, such as {"object":"chat.completion","choices":[...]}.
   * The gateway sends a respond body as HTTP 200 without calling a channel.
   */
  body?: unknown
  /**
   * Replacement model. For a user script the model must be in the API key's
   * model limits and the token group's models.
   */
  model?: string
  /** Request header changes; ignored for user scripts. */
  headers?: HookHeaders
  /** Preferred model for channel selection. */
  prefer_model?: string
  /** Preferred token group for channel selection. */
  prefer_group?: string
  /** Channel tags for selection; administrator scripts only. */
  channel_tags?: string[]
  /** Channel IDs to exclude; administrator scripts only. */
  exclude_channels?: number[]
  policy?: HookPolicy
}

interface ResponseHookInput {
  headers: HookHeaders
  /** Parsed JSON response body, or null when the client received a stream. */
  body: unknown
  info: HookInfo
  status_code: number
  stream: boolean
  /** Set for the final event of a stream. */
  terminal?: boolean
}

interface ResponseHookResult {
  action?: 'pass' | 'rewrite' | 'reject'
  message?: string
  /** Rejection status; response rejections may use only 4xx. */
  status_code?: number
  /** Full replacement JSON body for rewrite. */
  body?: unknown
  /** Response headers; user scripts may set only X-Hook-* headers. */
  headers?: HookHeaders
}

interface ObserveTerminal {
  format: string
  status: number
  usage?: unknown
  text?: string
}

interface ObserveHookInput {
  info: HookInfo
  terminal: ObserveTerminal
}

interface ObserveHookResult {
  action?: 'pass' | 'annotate'
  /** Log annotation written when action is annotate. */
  note?: string
  /** Administrator-only log tags; ignored for user scripts. */
  tags?: string[]
}

interface RedactItem {
  id: number
  scope: string
  path: string
  text: string
}

interface RedactHookInput {
  items: RedactItem[]
  info: HookInfo
}

interface RedactMatch {
  /** ID of the RedactItem this match belongs to. */
  id: number
  /** 1 through 32 lowercase letters, digits or underscores. */
  label: string
  /** Inclusive UTF-16 code-unit offset into RedactItem.text. */
  start: number
  /** Exclusive UTF-16 code-unit offset; must not split a surrogate pair. */
  end: number
  /**
   * Whether the gateway may restore this span. Built-in credentials and
   * administrator spans remain non-restorable.
   */
  restorable?: boolean
}

interface RedactHookResult {
  items: RedactMatch[]
}

/** Utilities available in every Hook script. */
declare const hookUtils: {
  /** Lowercase hexadecimal SHA-256 digest of UTF-8 text. */
  sha256(text: string): string
  /** Base64 encoding of UTF-8 text. */
  base64_encode(text: string): string
  /** Decoded UTF-8 text, or null when the input is not valid Base64. */
  base64_decode(text: string): string | null
}

/** Called before the gateway selects and calls an upstream channel. */
declare function requestHook(input: RequestHookInput): RequestHookResult
/** Called once for a complete answer or at a stream terminal event. */
declare function responseHook(input: ResponseHookInput): ResponseHookResult
/** Called at a stream terminal event without changing the answer bytes. */
declare function observeHook(input: ObserveHookInput): ObserveHookResult
/** Called to find text spans that the redaction policy should mask. */
declare function redactHook(input: RedactHookInput): RedactHookResult
/** Fallback for scripts that define none of the phase-specific hooks. */
declare function hook(
  input:
    | RequestHookInput
    | ResponseHookInput
    | ObserveHookInput
    | RedactHookInput,
  phase: 'request' | 'response' | 'observe' | 'redact'
): RequestHookResult | ResponseHookResult | ObserveHookResult | RedactHookResult
