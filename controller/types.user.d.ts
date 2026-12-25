// The Hook contract a user script is written against. The editor completes
// from this file; the host refuses the members the user level does not grant.

export {};

declare global {
  type RequestAction = "pass" | "rewrite" | "reject" | "respond";
  type ResponseAction = "pass" | "rewrite" | "reject" | "annotate";

  interface HookInfo {
    request_id?: string;
    model?: string;
    group?: string;
    path?: string;
    method?: string;
    stream: boolean;
    hook?: string;
    token_group?: string;
    token_id?: number;
    has_tools: boolean;
    context_chars: number;
    /** openai_chat, openai_responses, claude_messages, gemini or systemone. */
    protocol?: string;
    has_images: boolean;
    has_audio: boolean;
    tool_names?: string[];
    token_name?: string;
  }

  interface PolicyOverride {
    safeguard?: "force" | "skip";
    max_retries?: number;
    timeout_ms?: number;
  }

  interface RequestHookResult {
    action: RequestAction;
    body?: Record<string, unknown>;
    headers?: Record<string, string[]>;
    status?: number;
    message?: string;
    prefer_model?: string;
    prefer_group?: string;
    channel_tags?: string[];
    exclude_channels?: number[];
    policy?: PolicyOverride;
  }

  interface ResponseHookResult {
    action: ResponseAction;
    body?: Record<string, unknown>;
    headers?: Record<string, string[]>;
    status?: number;
    message?: string;
    note?: string;
  }

  interface RedactItem {
    id: number;
    scope: string;
    path: string;
    text: string;
  }

  interface RedactMatch {
    id: number;
    start: number;
    end: number;
    label: string;
    restorable?: boolean;
  }

  interface ScriptHookInput {
    kind: "request" | "response" | "observe" | "redact";
    side: "request" | "response";
    info: HookInfo;
    headers?: Record<string, string[]>;
    body?: unknown;
    status_code?: number;
    stream?: boolean;
    terminal?: string;
    items?: RedactItem[];
  }

  /** Hash helpers a user script may call. */
  const hookUtils: {
    sha256(text: string): string;
    base64_encode(text: string): string;
    base64_decode(text: string): string;
  };

  type RequestHook = (input: ScriptHookInput) => RequestHookResult | void;
  type ResponseHook = (input: ScriptHookInput) => ResponseHookResult | void;
  type ObserveHook = (input: ScriptHookInput) => { action?: "pass" | "annotate"; note?: string } | void;
  type RedactHook = (input: ScriptHookInput) => RedactMatch[] | { matches?: RedactMatch[] } | void;
}
