export type PlaygroundHookSample = {
  mode: 'request' | 'redact'
  label: string
  script: string
}

export const playgroundHookSamples: PlaygroundHookSample[] = [
  {
    mode: 'request',
    label: 'Pass through',
    script: `function requestHook(input) {
  return { action: 'pass' }
}`,
  },
  {
    mode: 'request',
    label: 'Answer directly',
    script: `function requestHook(input) {
  return {
    action: 'respond',
    body: {
      id: 'hook-answer',
      object: 'chat.completion',
      created: Math.floor(Date.now() / 1000),
      model: input.info.model,
      choices: [
        {
          index: 0,
          message: { role: 'assistant', content: 'This request was answered without calling the model.' },
          finish_reason: 'stop'
        }
      ]
    }
  }
}`,
  },
  {
    mode: 'redact',
    label: 'Mask a ticket number',
    script: `function redactHook(input) {
  const item = input.items?.[0]
  if (!item) return { matches: [] }
  const text = item.text
  const index = text.indexOf('TCK-')
  if (index < 0) return { matches: [] }
  return { matches: [{ id: item.id, start: index, end: index + 8, label: 'TICKET' }] }
}`,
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
