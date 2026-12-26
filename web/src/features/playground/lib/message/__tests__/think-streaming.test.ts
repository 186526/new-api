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
import { expect, test } from 'vitest'

import type { Message } from '../../../types'
import { getMessageContentState } from '../message-content-utils'
import {
  applyStreamingChunk,
  completeAssistantMessage,
  finalizeMessage,
  processStreamingContent,
  sanitizeMessagesOnLoad,
} from '../message-streaming-utils'
import { createLoadingAssistantMessage } from '../message-utils'

function append(message: Message, chunk: string): Message {
  return applyStreamingChunk(message, 'content', chunk)
}

function visible(message: Message): string {
  return getMessageContentState(message, message.versions[0].content)
    .displayContent
}

test('split markers stay hidden and raw versions are immutable', () => {
  const start = append(createLoadingAssistantMessage(), 'Answer<th')
  const thought = append(start, 'ink>first</thi')
  const answer = append(thought, 'nk>!<think> second </think>')

  expect(visible(start)).toBe('Answer')
  expect(visible(thought)).toBe('Answer')
  expect(thought.reasoning?.content).toBe('first')
  expect(thought.isReasoningStreaming).toBe(true)
  expect(visible(answer)).toBe('Answer!')
  expect(answer.reasoning?.content).toBe('first\n\n second')
  expect(answer.isReasoningStreaming).toBe(false)
  expect(answer.versions[0].content).toBe(
    'Answer<think>first</think>!<think> second </think>'
  )
  expect(completeAssistantMessage(answer).versions[0].content).toBe('Answer!')
  expect(
    getMessageContentState(answer, 'old<think>notes</think>').displayContent
  ).toBe('old')
})

test('an incomplete tag becomes literal text if the stream stops or diverges', () => {
  const partial = append(createLoadingAssistantMessage(), '  work <thin')
  expect(visible(partial)).toBe('  work ')
  expect(visible(append(partial, 'ly>  '))).toBe('  work <thinly>  ')
  expect(completeAssistantMessage(partial).versions[0].content).toBe(
    '  work <thin'
  )

  const thought = append(partial, 'k>first</th')
  expect(thought.reasoning?.content).toBe('first')
  expect(completeAssistantMessage(thought).reasoning?.content).toBe('first</th')
  expect(finalizeMessage(thought, 'API').reasoning?.content).toBe('API')
  const [restored] = sanitizeMessagesOnLoad([structuredClone(thought)])
  expect(restored.reasoning?.content).toBe('first</th')
})

test('independent streams, cumulative frames and restored versions share no mutable state', () => {
  const first = append(createLoadingAssistantMessage(), '<thi')
  const other = append(createLoadingAssistantMessage(), 'normal')
  const snapshot = append(first, '<think>notes</think>ok')
  const resumed = append(structuredClone(snapshot), ' done')
  expect(visible(other)).toBe('normal')
  expect(visible(snapshot)).toBe('ok')
  expect(visible(resumed)).toBe('ok done')
  expect(visible(append(first, 's>'))).toBe('<this>')
  expect(visible(first)).toBe('')
  expect(resumed.reasoning?.content).toBe('notes')
  expect(Object.keys(resumed.versions[0]).sort()).toEqual(['content', 'id'])
})

test('single-character chunks preserve internal whitespace between multiple thoughts', () => {
  const text = '  A \n<think> one \t</think> B<think>  two </think> C  '
  const streamed = [...text].reduce(
    (message, character) => processStreamingContent(message, character),
    createLoadingAssistantMessage()
  )
  expect(visible(streamed)).toBe('A \n B C')
  expect(streamed.reasoning?.content).toBe('one \t\n\n  two')
  const completed = completeAssistantMessage(streamed)
  expect(completed.versions[0].content).toBe(visible(streamed))
  expect(completed.reasoning?.content).toBe(streamed.reasoning?.content)
})
