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
import type { MessageVersion } from '../../types'

const OPEN = '<think>'
const CLOSE = '</think>'

interface ParsedThinkTags {
  visibleContent: string
  reasoning: string
  hasUnclosedTag: boolean
}

interface ThinkStream extends ParsedThinkTags {
  hasTag: boolean
  partialTag: string
  visibleWhitespace: string
  reasoningWhitespace: string
}

const emptyStream: ThinkStream = {
  visibleContent: '',
  reasoning: '',
  hasUnclosedTag: false,
  hasTag: false,
  partialTag: '',
  visibleWhitespace: '',
  reasoningWhitespace: '',
}

// Each immutable version owns its parse state without persisting it in chat history.
const streams = new WeakMap<MessageVersion, ThinkStream>()

function partialMarker(text: string, marker: string): string {
  const suffix = text.slice(1 - marker.length)
  const start = suffix.lastIndexOf('<')
  if (start === -1) return ''
  const partial = suffix.slice(start)
  return marker.startsWith(partial) ? partial : ''
}

function appendText(state: ThinkStream, text: string): void {
  if (!text) return
  if (!state.hasTag) {
    state.visibleContent += text
    return
  }

  // Trim only the new text. Whitespace becomes internal when more content arrives.
  const target = state.hasUnclosedTag ? 'reasoning' : 'visibleContent'
  const pending = state.hasUnclosedTag
    ? 'reasoningWhitespace'
    : 'visibleWhitespace'
  const addition = state[target] ? text : text.trimStart()
  const trimmed = addition.trimEnd()
  if (!trimmed) {
    state[pending] += addition
    return
  }
  state[target] += state[pending] + trimmed
  state[pending] = addition.slice(trimmed.length)
}

function enterReasoning(state: ThinkStream): void {
  if (state.hasTag) {
    appendText(state, '\n\n')
    return
  }

  // A message with no tags must retain the original leading and trailing spaces.
  state.hasTag = true
  const prefix = state.visibleContent.trimStart()
  state.visibleContent = prefix.trimEnd()
  state.visibleWhitespace = prefix.slice(state.visibleContent.length)
}

function consume(
  previous: ThinkStream,
  chunk: string,
  final: boolean
): ThinkStream {
  const text = previous.partialTag + chunk
  const state = { ...previous, partialTag: '' }
  let position = 0
  while (position < text.length) {
    const marker = state.hasUnclosedTag ? CLOSE : OPEN
    const index = text.indexOf(marker, position)
    if (index === -1) {
      const remaining = text.slice(position)
      if (!final) state.partialTag = partialMarker(remaining, marker)
      appendText(
        state,
        remaining.slice(0, remaining.length - state.partialTag.length)
      )
      break
    }

    appendText(state, text.slice(position, index))
    state.hasUnclosedTag = !state.hasUnclosedTag
    if (state.hasUnclosedTag) enterReasoning(state)
    position = index + marker.length
  }
  return state
}

export function appendThinkTags(
  previous: MessageVersion,
  current: MessageVersion,
  chunk: string
): ParsedThinkTags {
  const state =
    streams.get(previous) ?? consume(emptyStream, previous.content, false)
  const next = consume(state, chunk, false)
  streams.set(current, next)
  return next
}

export function getVisibleContent(
  version: MessageVersion,
  content: string
): string {
  const state = version.content === content ? streams.get(version) : undefined
  return state?.visibleContent ?? parseThinkTags(content).visibleContent
}

export function parseThinkTags(content: string): ParsedThinkTags {
  const { visibleContent, reasoning, hasUnclosedTag } = consume(
    emptyStream,
    content,
    true
  )
  return { visibleContent, reasoning, hasUnclosedTag }
}
