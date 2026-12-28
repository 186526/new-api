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
import type { ApiSampleLanguage } from '../constants'
import type { SampleContext } from './samples'

type Method = 'GET' | 'POST' | 'DELETE'
const objectMethods: Record<string, Method> = {
  'list-files': 'GET',
  'upload-file': 'POST',
  'retrieve-file': 'GET',
  'delete-file': 'DELETE',
  'download-file': 'GET',
  'list-batches': 'GET',
  'create-batch': 'POST',
  'retrieve-batch': 'GET',
  'cancel-batch': 'POST',
  'batch-output': 'GET',
  'retrieve-response': 'GET',
  'delete-response': 'DELETE',
}

function shell(value: string): string {
  return `'${value.replaceAll("'", "'\\''")}'`
}

function objectSample(
  id: string,
  lang: ApiSampleLanguage,
  ctx: SampleContext
): string {
  const method = objectMethods[id]
  const url = ctx.baseUrl + ctx.path
  const upload = id === 'upload-file'
  const create = id === 'create-batch'
  if (lang === 'curl') {
    const path = shell(url).replace(
      /\{(\w+_id)\}/,
      (_, key: string) => `'` + `"$${key.toUpperCase()}"` + `'`
    )
    const args = [
      `curl --max-time 60 -X ${method} ${path}`,
      `-H "Authorization: Bearer $${ctx.apiKeyEnv}"`,
    ]
    if (upload) args.push('-F purpose=batch', '-F file=@batch.jsonl')
    if (create) {
      args.push(
        "-H 'Content-Type: application/json'",
        `-d '{"input_file_id":"'"$FILE_ID"'","endpoint":"/v1/chat/completions","completion_window":"24h"}'`
      )
    }
    return args.join(' \\\n  ')
  }
  const path = JSON.stringify(url).replace(
    /\{(\w+_id)\}/,
    (_, key: string) => `" + os.environ["${key.toUpperCase()}"] + "`
  )
  const lines = [
    'import os, requests',
    `url = ${path}`,
    `headers = {"Authorization": "Bearer " + os.environ["${ctx.apiKeyEnv}"]}`,
  ]
  const args = ['url', 'headers=headers', 'timeout=60']
  if (upload) {
    lines.push('with open("batch.jsonl", "rb") as data:')
    args.push('data={"purpose":"batch"}', 'files={"file":data}')
  }
  if (create) {
    args.push(
      'json={"input_file_id":os.environ["FILE_ID"],"endpoint":"/v1/chat/completions","completion_window":"24h"}'
    )
  }
  lines.push(
    `${upload ? '    ' : ''}response = requests.${method.toLowerCase()}(${args.join(', ')})`,
    'response.raise_for_status()',
    'print(response.text)'
  )
  return lines.join('\n')
}

function socketSample(
  id: string,
  lang: ApiSampleLanguage,
  ctx: SampleContext
): string {
  const url = (ctx.baseUrl + ctx.path).replace(/^http/, 'ws')
  const response = id === 'responses-ws'
  const model =
    id === 'realtime' ? 'gpt-4o-realtime-preview' : 'gpt-4o-transcribe'
  const address = response ? url : `${url}?model=${model}`
  const event = JSON.stringify({
    type: 'response.create',
    model: ctx.model,
    input: 'Hello',
  })
  if (lang === 'curl') {
    const command = `timeout 60 websocat -t -H="Authorization: Bearer $${ctx.apiKeyEnv}" ${shell(address)}`
    return response ? `printf '%s\\n' ${shell(event)} | ${command}` : command
  }
  return [
    'import os',
    'from websockets.sync.client import connect',
    `headers = {"Authorization": "Bearer " + os.environ["${ctx.apiKeyEnv}"]}`,
    `with connect(${JSON.stringify(address)}, additional_headers=headers, open_timeout=10) as ws:`,
    ...(response ? [`    ws.send(${JSON.stringify(event)})`] : []),
    '    print(ws.recv(timeout=60))',
  ].join('\n')
}

function bodySample(
  id: string,
  lang: ApiSampleLanguage,
  ctx: SampleContext
): string {
  const claude = id === 'count-tokens'
  const headers = claude
    ? { 'x-api-key': ctx.apiKeyEnv, 'anthropic-version': '2023-06-01' }
    : { Authorization: ctx.apiKeyEnv }
  const bodies: Record<string, unknown> = {
    tokenize: { model: ctx.model, input: 'Hello' },
    'count-tokens': {
      model: ctx.model,
      messages: [{ role: 'user', content: 'Hello' }],
    },
    safeguard: {
      tool_uses: [
        {
          id: 'call_1',
          function: { name: 'Read', arguments: { path: 'notes.txt' } },
        },
      ],
      transcript: [{ role: 'user', text: 'Read my notes' }],
    },
  }
  const body = JSON.stringify(bodies[id])
  const url = ctx.baseUrl + ctx.path
  const auth = claude ? 'x-api-key' : 'Authorization'
  const prefix = claude ? '' : 'Bearer '
  if (lang === 'curl') {
    const args = [
      `curl --max-time 60 ${shell(url)}`,
      `-H "${auth}: ${prefix}$${ctx.apiKeyEnv}"`,
      "-H 'Content-Type: application/json'",
    ]
    if (claude) args.push("-H 'anthropic-version: 2023-06-01'")
    args.push(`-d ${shell(body)}`)
    return args.join(' \\\n  ')
  }
  return [
    'import os, requests',
    `headers = ${JSON.stringify(headers)}`,
    `headers["${auth}"] = "${prefix}" + os.environ["${ctx.apiKeyEnv}"]`,
    `response = requests.post(${JSON.stringify(url)}, headers=headers, json=${body}, timeout=60)`,
    'response.raise_for_status()',
    'print(response.json())',
  ].join('\n')
}

export function additionalSample(
  id: string,
  lang: ApiSampleLanguage,
  ctx: SampleContext
): string | null {
  if (Object.hasOwn(objectMethods, id)) return objectSample(id, lang, ctx)
  if (['responses-ws', 'realtime', 'realtime-translations'].includes(id)) {
    return socketSample(id, lang, ctx)
  }
  if (['tokenize', 'count-tokens', 'safeguard'].includes(id)) {
    return bodySample(id, lang, ctx)
  }
  return null
}
