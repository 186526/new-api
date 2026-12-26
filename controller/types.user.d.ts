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
  model?: string
  /** Group the request used to select a channel. */
  group?: string
  /** Numeric ID of the API key that paid for the request. */
  token_id?: number
  /** Group the API key belongs to. */
  token_group?: string
  /** Display name of the API key. */
  token_name?: string
  /** Request path, such as /v1/chat/completions. */
  path?: string
  /** HTTP method of the request. */
  method?: string
  /** Whether the client asked for a streamed answer. */
  stream: boolean
  request_id?: string
  hook?: string
  /** Whether the request declared at least one tool. */
  has_tools: boolean
  /** Total number of characters in the conversation text. */
  context_chars: number
  /** Wire protocol selected by the route. */
  protocol?: HookProtocol
  /** Whether the request carried at least one image. */
  has_images: boolean
  /** Whether the request carried audio input. */
  has_audio: boolean
  /** Declared tool names, at most 32 names of at most 128 characters each. */
  tool_names?: readonly string[]
}

type HookHeaders = Record<string, string[]>
interface HookCall {
  readonly info: Readonly<HookInfo>
  readonly scope?: 'global' | 'user'
  stream: boolean
}

/** Common fields across protocols. Other provider-specific members are preserved. */
interface RequestBody {
  model?: string
  messages?: Array<{
    role: string
    content?: string | unknown[] | null
    [key: string]: unknown
  }>
  input?: string | unknown[]
  contents?: unknown[]
  tools?: unknown[]
  stream?: boolean
  temperature?: number
  max_tokens?: number
  [key: string]: unknown
}

interface ResponseBody {
  id?: string
  model?: string
  object?: string
  choices?: Array<{
    message?: { role?: string; content?: string | null }
    finish_reason?: string | null
    [key: string]: unknown
  }>
  output?: unknown[]
  content?: unknown[]
  candidates?: unknown[]
  usage?: Record<string, unknown>
  [key: string]: unknown
}

interface RequestHookInput extends HookCall {
  kind: 'request'
  side: 'request'
  headers: HookHeaders | null
  body: RequestBody | null
}

interface HookPolicy {
  /** User scripts may only request additional checks. */
  safeguard?: 'force'
  max_retries?: 0 | 1 | 2 | 3
  /** Upstream timeout in milliseconds, 5000 to 300000. */
  timeout_ms?: number
}

interface RoutingHints {
  /** The API key and its group must both allow this model. */
  prefer_model?: string
  prefer_group?: string
  /** User scripts need routing permission for channel filters. */
  channel_tags?: string[]
  /** User scripts need routing permission for channel filters. */
  exclude_channels?: number[]
  policy?: HookPolicy
}

type Pass = { action?: 'pass' }
type RequestRewrite = { action: 'rewrite' } & (
  | { body: RequestBody; model?: string }
  | { model: string; body?: RequestBody }
)

type RequestHookResult =
  | (RoutingHints & (Pass | RequestRewrite))
  | { action: 'reject'; status?: number; message?: string }
  /** Return a complete protocol response without contacting an upstream. */
  | { action: 'respond'; status?: 200; body: ResponseBody }

interface ResponseHookInput extends HookCall {
  kind: 'response'
  side: 'response'
  headers: HookHeaders | null
  body: ResponseBody | null
  status_code?: number
  terminal?: string
}

type ResponseHookResult =
  | Pass
  | {
      action: 'rewrite'
      body: ResponseBody
      headers?: Record<`X-Hook-${string}`, string[]>
    }
  /** A response rejection requires an HTTP status between 400 and 499. */
  | { action: 'reject'; status: number; message?: string }

interface ObserveTerminal {
  format?: string
  status?: number
  finish_reason?: string
  usage?: unknown
  truncated: boolean
  error?: string
}

interface ObserveInput extends HookCall {
  kind: 'observe'
  side: 'response'
  stream: true
  body: null
  headers: HookHeaders
  status_code?: number
  terminal?: string
  observe: ObserveTerminal
}

type ObserveResult = Pass | { action: 'annotate'; note?: string }

interface RedactItem {
  id: number
  scope: string
  path: string
  text: string
}

interface RedactHookInput extends HookCall {
  kind: 'redact'
  side: 'request'
  stream: false
  headers: null
  body: null
  items?: RedactItem[]
}

interface RedactMatch {
  /** ID of the original RedactItem. */
  id: number
  /** Use an uppercase label such as TICKET. */
  label: string
  /** Inclusive UTF-16 offset in the original text. */
  start: number
  /** Exclusive UTF-16 offset in the original text. */
  end: number
  restorable?: boolean
}

interface RedactHookResult {
  matches?: RedactMatch[]
}

// QuickJS exposes these bindings both by name and as globalThis properties.
declare var hookUtils: {
  /** Lowercase hexadecimal SHA-256 digest of UTF-8 text. */
  sha256(text: string): string
  /** Encode UTF-8 text as Base64. */
  base64_encode(text: string): string
  /** Decode Base64 as UTF-8 text. */
  base64_decode(text: string): string
}

type ScriptHookInput =
  | RequestHookInput
  | ResponseHookInput
  | ObserveInput
  | RedactHookInput
type ScriptHookResult =
  | RequestHookResult
  | ResponseHookResult
  | ObserveResult
  | RedactHookResult
declare var __hookInput: ScriptHookInput

/** Run before channel selection. */
declare function requestHook(input: RequestHookInput): RequestHookResult
/** Use input.kind === 'observe' to inspect a completed stream. */
declare function responseHook(
  input: ResponseHookInput | ObserveInput
): ResponseHookResult | ObserveResult
/** Identify spans to mask before forwarding. */
declare function redactHook(input: RedactHookInput): RedactHookResult
/** Fallback when the current phase has no dedicated function. */
declare function hook(input: ScriptHookInput): ScriptHookResult

type RequestHook = (input: RequestHookInput) => RequestHookResult
type ResponseHook = (
  input: ResponseHookInput | ObserveInput
) => ResponseHookResult | ObserveResult
type RedactHook = (input: RedactHookInput) => RedactHookResult
type Hook = (input: ScriptHookInput) => ScriptHookResult
