interface HookInfo {
  request_id?: string
  model?: string
  group?: string
  path?: string
  method?: string
  stream: boolean
  hook?: string
  token_group?: string
  token_id?: number
  has_tools: boolean
  context_chars: number
}

interface RequestHookInput {
  kind: 'request'
  side: 'request'
  headers: Record<string, string[]>
  body: unknown
  info: HookInfo
  stream: boolean
}

interface ResponseHookInput {
  kind: 'response'
  side: 'response'
  headers: Record<string, string[]>
  body: unknown
  info: HookInfo
  status_code?: number
  stream: boolean
  terminal?: string
}

interface ObserveTerminal {
  format?: string
  status?: number
  finish_reason?: string
  usage?: unknown
  truncated: boolean
  error?: string
}

interface RedactItem {
  id: number
  scope: string
  path: string
  text: string
}

interface RedactMatch {
  id: number
  /** Start is inclusive; both ends count UTF-16 code units. */
  start: number
  /** End is exclusive; both ends count UTF-16 code units. */
  end: number
  /** Two to 64 uppercase letters, digits or underscores. */
  label: string
  /** Lets the gateway put the original text back when returning the answer. */
  restorable?: boolean
}

interface ObserveInput {
  kind: 'observe'
  side: 'response'
  headers: Record<string, string[]>
  body: null
  info: HookInfo
  status_code?: number
  stream: true
  terminal?: string
  observe: ObserveTerminal
}

interface RedactInput {
  kind: 'redact'
  side: 'request'
  headers: Record<string, string[]>
  body: null
  info: HookInfo
  stream: boolean
  items: RedactItem[]
}

interface RedactResult {
  matches: RedactMatch[]
}

type RequestHookResult =
  | { action?: 'pass' }
  | {
      action: 'rewrite'
      body?: unknown
      model?: string
      headers?: Record<string, string[]>
    }
  | { action: 'reject'; status?: number; message?: string }

type ResponseHookResult =
  | { action?: 'pass' }
  | { action: 'rewrite'; body?: unknown; headers?: Record<string, string[]> }
  | { action: 'reject'; status?: number; message?: string }

type ObserveResult =
  | { action?: 'pass' }
  | { action: 'annotate'; note: string; tags?: Record<string, string> }

/** Runs before the request leaves the gateway for an upstream. */
declare function requestHook(input: RequestHookInput): RequestHookResult
/** Runs once after a complete answer and once at a stream's terminal event. */
declare function responseHook(input: ResponseHookInput): ResponseHookResult
/** Runs instead of either function when only hook is defined. */
declare function hook(
  input: RequestHookInput | ResponseHookInput | ObserveInput | RedactInput
): RequestHookResult | ResponseHookResult | ObserveResult | RedactResult
/** Finds the spans to redact in the items the gateway hands it. */
declare function redactHook(input: RedactInput): RedactResult
/** The call the gateway is running this script for. */
declare const __hookInput:
  | RequestHookInput
  | ResponseHookInput
  | ObserveInput
  | RedactInput
