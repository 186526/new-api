interface HookInfo {
  request_id?: string
  model?: string
  group?: string
  path?: string
  method?: string
  stream: boolean
  hook?: string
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

type ObserveResult = { action?: 'pass' } | { action: 'annotate'; note: string }

/** Runs before the request leaves the gateway for an upstream. */
declare function requestHook(input: RequestHookInput): RequestHookResult
/** Runs once after a complete answer and once at a stream's terminal event. */
declare function responseHook(input: ResponseHookInput): ResponseHookResult
/** Runs instead of either function when only hook is defined. */
declare function hook(
  input: RequestHookInput | ResponseHookInput | ObserveInput
): RequestHookResult | ResponseHookResult | ObserveResult
/** The call the gateway is running this script for. */
declare const __hookInput: RequestHookInput | ResponseHookInput | ObserveInput
