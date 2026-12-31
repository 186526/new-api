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
import { API_KEY_ENV } from '../constants'
import { bearerHeaders, curlRequest, indentedJson } from './mcp-samples'

export const decisionEndpoints = [
  { label: 'OpenAI Decisions', path: '/v1/decisions' },
  { label: 'TypeSafe System One', path: '/v1/systemone' },
  { label: 'Gemini Decisions', path: '/v1beta/decisions' },
] as const

type DecisionPath = (typeof decisionEndpoints)[number]['path']

const model = 'jev-latest'
const input = 'The same order was charged twice.'
const instructions = 'Which team should handle this ticket?'
const criteria = { billing: 'Payments and refunds', support: 'Technical help' }
const choice = { type: 'choice', instructions }
const questions = { team: { ...choice, criteria } }
const choices = Object.entries(criteria).map(([value, description]) => ({
  value,
  description,
}))
const ordered = [{ name: 'team', ...choice, choices }]

function decisionBody(path: DecisionPath) {
  switch (path) {
    case '/v1/decisions':
      return { model, input, questions: ordered }
    case '/v1/systemone':
      return { model, state: input, questions }
    case '/v1beta/decisions':
      return { model, input, questions }
  }
}

function decisionResponse(path: DecisionPath) {
  const probabilities = { billing: 0.97, support: 0.03 }
  const answer = {
    type: 'choice',
    choice: 'billing',
    confidence: 0.94,
    probabilities,
  }
  const usage = { input_tokens: 64, output_tokens: 0 }
  if (path === '/v1beta/decisions') {
    return {
      model,
      answers: { team: { ...answer, confidence: 0.97 } },
      usage: {
        total_input_tokens: 64,
        total_output_tokens: 0,
        total_tokens: 64,
        input_tokens_by_modality: [{ modality: 'text', tokens: 64 }],
      },
    }
  }
  if (path === '/v1/systemone') {
    return { model, answers: { team: answer }, usage }
  }
  const orderedProbabilities = Object.entries(probabilities).map(
    ([value, probability]) => ({ value, probability })
  )
  return {
    model,
    answers: [{ name: 'team', ...answer, probabilities: orderedProbabilities }],
    usage: {
      ...usage,
      total_tokens: 64,
      input_tokens_details: { cached_tokens: 0, cache_write_tokens: 0 },
      output_tokens_details: { reasoning_tokens: 0 },
    },
  }
}

export function decisionExamples(
  baseUrl: string,
  path: DecisionPath
): Record<string, string> {
  const url = baseUrl + path
  const headers = bearerHeaders({
    baseUrl,
    path,
    model,
    apiKeyEnv: API_KEY_ENV,
  })
  const body = decisionBody(path)
  return {
    cURL: curlRequest(url, headers, body).replace(
      /^curl /,
      'curl --max-time 30 '
    ),
    Python: `import os
import requests

response = requests.post(
    ${JSON.stringify(url)},
    headers={"Authorization": "Bearer " + os.environ["${API_KEY_ENV}"]},
    json=${indentedJson(body, '    ')},
    timeout=30,
)
response.raise_for_status()
print(response.json()["answers"])`,
    TypeScript: `const apiKey = process.env.${API_KEY_ENV}
if (!apiKey) throw new Error("${API_KEY_ENV}")

const response = await fetch(${JSON.stringify(url)}, {
  method: "POST",
  headers: {
    "Authorization": "Bearer " + apiKey,
    "Content-Type": "application/json",
  },
  body: JSON.stringify(${indentedJson(body, '  ')}),
  signal: AbortSignal.timeout(30_000),
})
if (!response.ok) throw new Error(await response.text())
console.log(await response.json())`,
    'response.json': JSON.stringify(decisionResponse(path), null, 2),
  }
}

export const decisionHook = `request.on({ family: "conversation" }).addHook(async (it, ctx) => {
  const last = it.messages?.at(-1)
  if (last?.role !== "user" || typeof last.content !== "string") return
  const result = await ctx.tools.decide({
    model: "${model}",
    input: last.content,
    questions: ${indentedJson(ordered, '    ')},
  })
  if (result.skipped_in_preview) return
  const answer = result.answers[0]
  if (answer?.type === "choice" && answer.choice === "billing") {
    it.temperature = 0.2
  }
})`
