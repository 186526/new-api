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
import { describe, expect, test } from 'vitest'

import { parseStreamFrame } from '../../streaming/stream-utils'
import {
  applyChatCompletionResponse,
  applyServerTools,
  applyStreamingChunk,
  completeAssistantMessage,
} from '../message-streaming-utils'
import { createLoadingAssistantMessage } from '../message-utils'

const reasoningCases = [
  {
    name: 'preserves reasoning_content',
    fields: { reasoning_content: 'Thought' },
    expected: 'Thought',
  },
  {
    name: 'accepts reasoning when reasoning_content is absent',
    fields: { reasoning: 'Thought' },
    expected: 'Thought',
  },
  {
    name: 'accepts reasoning when reasoning_content is null',
    fields: { reasoning_content: null, reasoning: 'Thought' },
    expected: 'Thought',
  },
  {
    name: 'prefers reasoning_content without appending reasoning',
    fields: { reasoning_content: 'Thought', reasoning: 'Other thought' },
    expected: 'Thought',
  },
  {
    name: 'preserves an explicitly empty reasoning_content',
    fields: { reasoning_content: '', reasoning: 'Other thought' },
    expected: undefined,
  },
  {
    name: 'keeps content-only responses free of reasoning',
    fields: {},
    expected: undefined,
  },
  {
    name: 'ignores null reasoning fields',
    fields: { reasoning_content: null, reasoning: null },
    expected: undefined,
  },
  {
    name: 'preserves think-tag extraction without reasoning fields',
    fields: { content: '<think>Thought</think>Answer' },
    expected: 'Thought',
  },
]

describe('chat completion reasoning', () => {
  test.each(reasoningCases)('streaming: $name', ({ fields, expected }) => {
    const { updates } = parseStreamFrame(
      JSON.stringify({
        choices: [{ delta: { content: 'Answer', ...fields } }],
      })
    )
    let message = createLoadingAssistantMessage(0)

    for (const update of updates) {
      message = applyStreamingChunk(message, update.type, update.chunk)
    }
    const completed = completeAssistantMessage(message)

    expect(completed.reasoning?.content).toBe(expected)
    expect(completed.versions[0].content).toBe('Answer')
    expect(completed.status).toBe('complete')
    expect(completed.isReasoningStreaming).toBe(false)
  })

  test.each(reasoningCases)('non-streaming: $name', ({ fields, expected }) => {
    const completed = applyChatCompletionResponse(
      createLoadingAssistantMessage(0),
      {
        id: 'chatcmpl-test',
        object: 'chat.completion',
        created: 0,
        model: 'test-model',
        choices: [
          {
            index: 0,
            message: { role: 'assistant', content: 'Answer', ...fields },
            finish_reason: 'stop',
          },
        ],
      }
    )

    expect(completed).not.toBeNull()
    expect(completed?.reasoning?.content).toBe(expected)
    expect(completed?.versions[0].content).toBe('Answer')
    expect(completed?.status).toBe('complete')
    expect(completed?.isReasoningStreaming).toBe(false)
  })

  test('emits reasoning before content when both occur in one delta', () => {
    const { updates } = parseStreamFrame(
      JSON.stringify({
        choices: [{ delta: { reasoning: 'Thought', content: 'Answer' } }],
      })
    )

    expect(updates).toEqual([
      { type: 'reasoning', chunk: 'Thought' },
      { type: 'content', chunk: 'Answer' },
    ])
  })
})

const serverTools = [
  {
    tool: 'web_search' as const,
    query: 'weather tomorrow',
    status: 'ok' as const,
    results_count: 1,
    results: [{ title: 'Forecast', url: 'https://weather.example/' }],
  },
]

describe('server tool trace on the assistant message', () => {
  test('attaches the trace and promotes a loading message to streaming', () => {
    const message = applyServerTools(
      createLoadingAssistantMessage(0),
      serverTools
    )

    expect(message.serverTools).toEqual(serverTools)
    expect(message.status).toBe('streaming')
  })

  test('keeps a completed message completed', () => {
    const completed = completeAssistantMessage(createLoadingAssistantMessage(0))
    const message = applyServerTools(completed, serverTools)

    expect(message.status).toBe('complete')
    expect(message.serverTools).toEqual(serverTools)
  })

  test('leaves a failed message untouched', () => {
    const failed = {
      ...createLoadingAssistantMessage(0),
      status: 'error' as const,
    }

    expect(applyServerTools(failed, serverTools)).toBe(failed)
  })

  test('keeps the trace after the answer is finalized', () => {
    const streamed = applyServerTools(
      createLoadingAssistantMessage(0),
      serverTools
    )
    const completed = completeAssistantMessage(streamed)

    expect(completed.status).toBe('complete')
    expect(completed.serverTools).toEqual(serverTools)
  })

  test('uses the trace attached by the non-streaming chat handler', () => {
    const completed = applyChatCompletionResponse(
      createLoadingAssistantMessage(0),
      {
        id: 'chatcmpl-test',
        object: 'chat.completion',
        created: 0,
        model: 'test-model',
        choices: [
          {
            index: 0,
            message: { role: 'assistant', content: 'Answer' },
            finish_reason: 'stop',
          },
        ],
      }
    )
    const withTrace = applyServerTools(
      completed ?? createLoadingAssistantMessage(0),
      serverTools
    )

    expect(withTrace.status).toBe('complete')
    expect(withTrace.serverTools).toEqual(serverTools)
  })
})
