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
export type PlaygroundHookSample = {
  mode: 'request' | 'redact'
  label: string
  script: string
}

export const playgroundHookSamples: PlaygroundHookSample[] = [
  {
    mode: 'request',
    label: 'Pass through',
    script: `request.on().addHook(() => ({ action: 'pass' }))`,
  },
  {
    mode: 'request',
    label: 'Answer directly',
    script: `request.on({family: 'conversation'}).addHook(input => {
  return {
    action: 'respond',
    body: {
      id: 'hook-answer',
      object: 'chat.completion',
      created: Math.floor(Date.now() / 1000),
      model: input.model,
      choices: [
        {
          index: 0,
          message: { role: 'assistant', content: 'This request was answered without calling the model.' },
          finish_reason: 'stop'
        }
      ]
    }
  }
})`,
  },
  {
    mode: 'redact',
    label: 'Mask a ticket number',
    script: `redaction.on().addHook(input => {
  const item = input.items?.[0]
  if (!item) return { matches: [] }
  const text = item.text
  const index = text.indexOf('TCK-')
  if (index < 0) return { matches: [] }
  return { matches: [{ id: item.id, start: index, end: index + 8, label: 'TICKET' }] }
})`,
  },
]

export const defaultRequestSample = `{
  "model": "gpt-4o-mini",
  "stream": false,
  "messages": [{ "role": "user", "content": "Ping" }]
}`

export const defaultResponseSample = `{
  "object": "chat.completion",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "Pong" },
      "finish_reason": "stop"
    }
  ]
}`

export const defaultRedactSample =
  'Ticket TCK-1024 for 0921 and bob@example.invalid'
