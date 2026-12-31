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
import type { TFunction } from 'i18next'

import type {
  ApiClientRouteApproach,
  ApiClientRouteId,
  ApiEndpointAuth,
  ApiEndpointStream,
  ApiGuideAnchor,
  ApiProtocolFilter,
  ApiProtocolGroupId,
  ApiProtocolId,
  ApiQuickStartEntry,
} from '../constants'

export function guideTitle(t: TFunction, guide: ApiGuideAnchor): string {
  switch (guide) {
    case 'replay':
      return t('apiDocs.nav.replay', { defaultValue: 'Replay guide' })
    case 'hooks':
      return t('apiDocs.nav.hooks', { defaultValue: 'Hook script guide' })
    case 'decisions':
      return t('apiDocs.nav.decisions', { defaultValue: 'Decisions' })
  }
}

/**
 * Every user-visible string on the page, written as a literal `t()` call.
 *
 * Each call passes the English text as `defaultValue`. The locale JSON files
 * are maintained outside this feature: until they carry an `apiDocs.*` key,
 * `t()` answers with the key itself, so the fallback is what a reader sees.
 * A translation replaces it as soon as one exists, without touching this file.
 */
export function protocolTitle(t: TFunction, id: ApiProtocolId): string {
  switch (id) {
    case 'files-batches':
      return t('Files and batches')
    case 'openai-chat':
      return t('apiDocs.protocol.openaiChat.title', {
        defaultValue: 'OpenAI Chat Completions',
      })
    case 'openai-responses':
      return t('apiDocs.protocol.openaiResponses.title', {
        defaultValue: 'OpenAI Responses',
      })
    case 'anthropic':
      return t('apiDocs.protocol.anthropic.title', {
        defaultValue: 'Anthropic Messages',
      })
    case 'gemini':
      return t('apiDocs.protocol.gemini.title', {
        defaultValue: 'Gemini generateContent',
      })
    case 'systemone':
      return t('apiDocs.protocol.systemone.title', {
        defaultValue: 'System One',
      })
    case 'moonshot-service':
      return t('apiDocs.protocol.moonshotService.title', {
        defaultValue: 'Moonshot Service',
      })
    case 'deepseek-tools':
      return t('apiDocs.protocol.deepseekTools.title', {
        defaultValue: 'DeepSeek Search and Fetch',
      })
    case 'mcp':
      return t('apiDocs.protocol.mcp.title', { defaultValue: 'MCP Server' })
  }
}

export function groupTitle(t: TFunction, id: ApiProtocolGroupId): string {
  switch (id) {
    case 'model':
      return t('apiDocs.group.model.title', {
        defaultValue: 'Model protocols',
      })
    case 'tools':
      return t('apiDocs.group.tools.title', {
        defaultValue: 'Gateway and search tools',
      })
    case 'service':
      return t('apiDocs.group.service.title', {
        defaultValue: 'Protocol services',
      })
  }
}

export function groupSummary(t: TFunction, id: ApiProtocolGroupId): string {
  switch (id) {
    case 'model':
      return t('apiDocs.group.model.summary', {
        defaultValue:
          'Talk to models through the wire protocol your SDK already speaks.',
      })
    case 'tools':
      return t('apiDocs.group.tools.summary', {
        defaultValue:
          'Endpoints the gateway itself serves: decisions, search and page fetches.',
      })
    case 'service':
      return t('Files, batches and MCP tools')
  }
}

/** Label of one filter chip, `all` included. */
export function filterLabel(t: TFunction, filter: ApiProtocolFilter): string {
  switch (filter) {
    case 'all':
      return t('apiDocs.filter.all', { defaultValue: 'All protocols' })
    case 'model':
      return t('apiDocs.filter.model', { defaultValue: 'Model protocols' })
    case 'tools':
      return t('apiDocs.filter.tools', { defaultValue: 'Tool endpoints' })
    case 'service':
      return groupTitle(t, 'service')
  }
}

export function protocolSummary(t: TFunction, id: ApiProtocolId): string {
  switch (id) {
    case 'files-batches':
      return t(
        'Use the file and batch IDs returned by the gateway. OpenAI and Azure channels store the data.'
      )
    case 'openai-chat':
      return t('apiDocs.protocol.openaiChat.summary', {
        defaultValue:
          'Drop-in OpenAI chat endpoint. Point any OpenAI SDK at /v1 and send a message list.',
      })
    case 'openai-responses':
      return t('apiDocs.protocol.openaiResponses.summary', {
        defaultValue:
          'The Responses API: send input, read output_text. /compact stores the compacted conversation.',
      })
    case 'anthropic':
      return t('apiDocs.protocol.anthropic.summary', {
        defaultValue:
          'Claude Messages contract with the anthropic-version header, served on /v1/messages.',
      })
    case 'gemini':
      return t('apiDocs.protocol.gemini.summary', {
        defaultValue:
          'Native Gemini shape: contents, parts and candidates, with the model name in the path.',
      })
    case 'systemone':
      return t('apiDocs.protocol.systemone.summary', {
        defaultValue:
          'TypeSafe decision models answer typed questions about text and state with probabilities, labels or scores.',
      })
    case 'moonshot-service':
      return t('apiDocs.protocol.moonshotService.summary', {
        defaultValue:
          'Search and fetch for Kimi Code. Set base_url to /moonshot.service/v1; the client appends /search or /fetch itself.',
      })
    case 'deepseek-tools':
      return t('apiDocs.protocol.deepseekTools.summary', {
        defaultValue:
          'The upstream tools contract, plus the Codex standalone search endpoint.',
      })
    case 'mcp':
      return t('apiDocs.protocol.mcp.summary', {
        defaultValue:
          'Use JSON-RPC 2.0 to call web_search, web_fetch and safeguard_classifier.',
      })
  }
}

/** Empty string when the protocol has no note to show. */
export function protocolNote(t: TFunction, id: ApiProtocolId): string {
  switch (id) {
    case 'systemone':
      return t('apiDocs.protocol.systemone.note', {
        defaultValue:
          'Use an authorized decision model or alias with System One, OpenAI Decisions or Gemini Decisions.',
      })
    case 'moonshot-service':
      return t('apiDocs.protocol.moonshotService.note', {
        defaultValue:
          'The client treats any non-200 answer as a failed call. /search answers JSON; /fetch answers text/markdown, not JSON. A range read goes in the url fragment: #offset=N&max_chars=M.',
      })
    case 'deepseek-tools':
      return t('apiDocs.protocol.deepseekTools.modelNote', {
        defaultValue:
          '/v1/tools/* selects tools-search or tools-fetch automatically. /v1/alpha/search requires a model your key can call for Alpha Search.',
      })
    case 'mcp':
      return t('apiDocs.protocol.mcp.note', {
        defaultValue:
          'Send all MCP messages to POST /mcp. GET /mcp returns 405. Since protocol version 2025-06-18 tools/list carries outputSchema and tools/call carries structuredContent.',
      })
    case 'gemini':
      return t('apiDocs.protocol.gemini.note', {
        defaultValue:
          'Streaming is the same body at :streamGenerateContent?alt=sse; :generateContent answers one body.',
      })
    default:
      return ''
  }
}

export function protocolAuth(t: TFunction, id: ApiProtocolId): string {
  switch (id) {
    case 'anthropic':
      return t('apiDocs.auth.anthropic', {
        defaultValue: 'x-api-key: <API key> plus anthropic-version: 2023-06-01',
      })
    case 'gemini':
      return t('apiDocs.auth.geminiKey', {
        defaultValue:
          'The API key goes in the key query parameter or the x-goog-api-key header.',
      })
    default:
      return t('apiDocs.auth.bearer', {
        defaultValue: 'Authorization: Bearer <API key>',
      })
  }
}

export function endpointDescription(t: TFunction, id: string): string {
  switch (id) {
    case 'tokenize':
      return t('Count input tokens')
    case 'realtime':
      return t('Start a realtime session')
    case 'realtime-translations':
      return t('Translate live audio')
    case 'responses-ws':
      return t('Send response.create events')
    case 'retrieve-response':
      return t('Retrieve a stored response')
    case 'delete-response':
      return t('Delete a stored response')
    case 'count-tokens':
      return t('Count Claude input tokens')
    case 'safeguard':
      return t('Review tool calls')
    case 'list-files':
      return t('List files')
    case 'upload-file':
      return t('Upload a JSONL file')
    case 'retrieve-file':
      return t('Get file details')
    case 'delete-file':
      return t('Delete file')
    case 'download-file':
      return t('Download file')
    case 'list-batches':
      return t('List batches')
    case 'create-batch':
      return t('Create a batch')
    case 'retrieve-batch':
      return t('Check batch status')
    case 'cancel-batch':
      return t('Cancel batch')
    case 'batch-output':
      return t('Download batch output')
    case 'chat-completions':
      return t('apiDocs.endpoint.chatCompletions', {
        defaultValue: 'Create a chat completion from a message list.',
      })
    case 'models':
      return t('apiDocs.endpoint.models', {
        defaultValue: 'List the models this key can call.',
      })
    case 'responses':
      return t('apiDocs.endpoint.responses', {
        defaultValue: 'Create a response from a prompt or input items.',
      })
    case 'responses-compact':
      return t('apiDocs.endpoint.responsesCompact', {
        defaultValue: 'Compact a conversation and return the stored form.',
      })
    case 'messages':
      return t('apiDocs.endpoint.messages', {
        defaultValue: 'Create a Claude message.',
      })
    case 'generate-content':
      return t('apiDocs.endpoint.generateContent', {
        defaultValue: 'Generate text with a Gemini model.',
      })
    case 'systemone-models':
      return t('apiDocs.endpoint.systemoneModels', {
        defaultValue: 'List the decision models this key can call.',
      })
    case 'systemone-decide':
      return t('apiDocs.endpoint.systemoneDecide', {
        defaultValue: 'Ask typed questions about a state and read the answers.',
      })
    case 'moonshot-search':
      return t('apiDocs.endpoint.moonshotSearch', {
        defaultValue: 'Search the web and return ranked results.',
      })
    case 'moonshot-fetch':
      return t('apiDocs.endpoint.moonshotFetch', {
        defaultValue:
          'Fetch a page and return its extracted body as text/markdown. Append #offset=N&max_chars=M to the url to read one range.',
      })
    case 'tools-search':
      return t('apiDocs.endpoint.toolsSearch', {
        defaultValue: 'Search the web through the DeepSeek contract.',
      })
    case 'tools-fetch':
      return t('apiDocs.endpoint.toolsFetch', {
        defaultValue:
          'Fetch a page through the DeepSeek contract; the answer is JSON.',
      })
    case 'alpha-search':
      return t('apiDocs.endpoint.alphaSearch', {
        defaultValue: 'Standalone search for Codex-style clients.',
      })
    case 'mcp':
      return t('apiDocs.endpoint.mcp', {
        defaultValue: 'Initialize the client, list tools, or call a tool.',
      })
    default:
      return ''
  }
}

/** What the streaming column says for one endpoint. */
export function endpointStreamLabel(
  t: TFunction,
  stream: ApiEndpointStream
): string {
  switch (stream) {
    case 'ws':
      return 'WebSocket'
    case 'sse':
      return t('apiDocs.stream.sse', { defaultValue: 'SSE' })
    case 'none':
      return t('apiDocs.stream.none', { defaultValue: 'No' })
  }
}

/** What a stream does, in a sentence: `SSE` alone says little on its own. */
export function endpointStreamDescription(
  t: TFunction,
  stream: ApiEndpointStream
): string {
  switch (stream) {
    case 'ws':
      return t('Upgrade the connection with HTTP GET')
    case 'sse':
      return t('apiDocs.stream.sseDescription', {
        defaultValue: 'Streams when the request sets stream: true',
      })
    case 'none':
      return t('apiDocs.stream.noneDescription', {
        defaultValue: 'One response body, no stream',
      })
  }
}

/** The authentication column: the protocol default or the endpoint's own. */
export function endpointAuthLabel(
  t: TFunction,
  auth: ApiEndpointAuth | undefined
): string {
  switch (auth) {
    case 'model-family':
      return t('apiDocs.auth.modelFamily', {
        defaultValue:
          'Any key; the request headers pick which model family answers',
      })
    case undefined:
      return t('apiDocs.auth.sameAsProtocol', {
        defaultValue: 'Same as this protocol',
      })
  }
}

/**
 * A minimal request written as field names, e.g. `model · messages[]`. Field
 * names are identifiers and stay untranslated; only the empty state is copied.
 */
export function endpointRequestShapeLabel(
  t: TFunction,
  fields: readonly string[]
): string {
  if (fields.length === 0) {
    return t('apiDocs.requestShape.none', { defaultValue: 'No request body' })
  }
  return fields.join(' · ')
}

// ---------------------------------------------------------------------------
// Quick start
// ---------------------------------------------------------------------------

/** Heading of one of the three quick-start steps, numbered by the caller. */
export function quickStartStepTitle(
  t: TFunction,
  step: 'credentials' | 'entry' | 'message'
): string {
  switch (step) {
    case 'credentials':
      return t('apiDocs.quickStart.step.credentials.title', {
        defaultValue: 'Set the API key',
      })
    case 'entry':
      return t('apiDocs.quickStart.step.entry.title', {
        defaultValue: 'Choose the client you already use',
      })
    case 'message':
      return t('apiDocs.quickStart.step.message.title', {
        defaultValue: 'Send one message',
      })
  }
}

export function quickStartStepBody(
  t: TFunction,
  step: 'credentials' | 'entry' | 'message'
): string {
  switch (step) {
    case 'credentials':
      return t('apiDocs.quickStart.step.credentials.body', {
        defaultValue:
          'Create a key in the console, then export it. Every example below reads this variable.',
      })
    case 'entry':
      return t('apiDocs.quickStart.step.entry.body', {
        defaultValue:
          'Each tab sends the same message through a different protocol.',
      })
    case 'message':
      return t('apiDocs.quickStart.step.message.body', {
        defaultValue: 'Run the request and expect a short reply.',
      })
  }
}

/** Tab label of one entry point. */
export function quickStartEntryLabel(
  t: TFunction,
  entry: ApiQuickStartEntry
): string {
  switch (entry) {
    case 'curl':
      return t('apiDocs.quickStart.entry.curl', { defaultValue: 'cURL' })
    case 'openai-sdk':
      return t('apiDocs.quickStart.entry.openaiSdk', {
        defaultValue: 'OpenAI SDK',
      })
    case 'claude-code':
      return t('apiDocs.quickStart.entry.claudeCode', {
        defaultValue: 'Claude Code',
      })
    case 'gemini-sdk':
      return t('apiDocs.quickStart.entry.geminiSdk', {
        defaultValue: 'Gemini SDK',
      })
  }
}

// ---------------------------------------------------------------------------
// Client routing matrix
// ---------------------------------------------------------------------------

export function clientRouteLabel(t: TFunction, id: ApiClientRouteId): string {
  switch (id) {
    case 'openai-sdk':
      return t('apiDocs.routing.client.openaiSdk', {
        defaultValue: 'OpenAI SDK, Cursor and compatible clients',
      })
    case 'openai-responses':
      return t('apiDocs.routing.client.openaiResponses', {
        defaultValue: 'Codex CLI and Responses clients',
      })
    case 'anthropic':
      return t('apiDocs.routing.client.anthropic', {
        defaultValue: 'Claude Code and Anthropic SDK',
      })
    case 'gemini':
      return t('apiDocs.routing.client.gemini', {
        defaultValue: 'Google GenAI SDK',
      })
    case 'tools':
      return t('apiDocs.routing.client.tools', {
        defaultValue: 'Web search and page fetch',
      })
    case 'mcp':
      return t('apiDocs.routing.client.mcp', {
        defaultValue: 'IDE and agent tools',
      })
  }
}

export function clientRouteApproachLabel(
  t: TFunction,
  approach: ApiClientRouteApproach
): string {
  switch (approach) {
    case 'base-url':
      return t('apiDocs.routing.approach.baseUrl', {
        defaultValue: 'Point the base URL here',
      })
    case 'http':
      return t('apiDocs.routing.approach.http', {
        defaultValue: 'Call the path over HTTP',
      })
    case 'mcp-servers':
      return t('apiDocs.routing.approach.mcpServers', {
        defaultValue: 'Add it as an MCP server',
      })
  }
}
