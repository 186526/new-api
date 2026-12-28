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
import type { BundledLanguage } from 'shiki/bundle/web'

// ---------------------------------------------------------------------------
// Code-sample registry
// ---------------------------------------------------------------------------
//
// Each sample is keyed by language and endpoint type. The endpoint type comes
// from the model's `supported_endpoint_types`; we render samples only for the
// types the model actually supports. This keeps copy-pasted code accurate and
// provider-shaped (OpenAI vs Anthropic vs Gemini, etc.).

export type Lang = 'curl' | 'python' | 'typescript' | 'javascript'

export const LANG_LABELS: Record<Lang, string> = {
  curl: 'cURL',
  python: 'Python',
  typescript: 'TypeScript',
  javascript: 'JavaScript',
}

export const LANG_HIGHLIGHT: Record<Lang, BundledLanguage> = {
  curl: 'bash',
  python: 'python',
  typescript: 'typescript',
  javascript: 'javascript',
}

export type SampleContext = {
  baseUrl: string
  apiKeyEnv: string
  modelName: string
  endpointType: string
  endpointPath: string
}

export function buildSystemOneSample(lang: Lang, ctx: SampleContext): string {
  const url = `${ctx.baseUrl}${ctx.endpointPath}`
  const bodyJson = JSON.stringify(
    {
      model: ctx.modelName,
      state: {
        text: 'A customer cannot sign in after resetting the password.',
      },
      questions: {
        is_support_request: {
          type: 'choice',
          instructions: 'Decide whether the customer asks for help.',
          criteria: {
            yes: 'The customer is asking for assistance.',
            no: 'The customer is stating a fact and asks for nothing.',
          },
        },
      },
    },
    null,
    2
  )

  if (lang === 'curl') {
    return [
      `curl ${url} \\`,
      `  -H "Authorization: Bearer $${ctx.apiKeyEnv}" \\`,
      `  -H "Content-Type: application/json" \\`,
      `  -d '${bodyJson.replaceAll('\n', '\n     ')}'`,
    ].join('\n')
  }
  if (lang === 'python') {
    return [
      'import requests',
      '',
      `response = requests.post(`,
      `    "${url}",`,
      `    headers={"Authorization": "Bearer <YOUR_API_KEY>"},`,
      '    json={',
      `        "model": "${ctx.modelName}",`,
      `        "state": {`,
      `            "text": "A customer cannot sign in after resetting the password."`,
      `        },`,
      `        "questions": {`,
      `            "is_support_request": {`,
      `                "type": "choice",`,
      `                "instructions": "Decide whether the customer asks for help.",`,
      `                "criteria": {`,
      `                    "yes": "The customer is asking for assistance.",`,
      `                    "no": "The customer is stating a fact and asks for nothing.",`,
      `                },`,
      `            }`,
      `        },`,
      `    },`,
      ')',
      '',
      'print(response.json())',
    ].join('\n')
  }
  if (lang === 'typescript') {
    return [
      `const response = await fetch('${url}', {`,
      `  method: 'POST',`,
      `  headers: {`,
      `    Authorization: \`Bearer \${process.env.${ctx.apiKeyEnv}}\`,`,
      `    'Content-Type': 'application/json',`,
      `  },`,
      `  body: JSON.stringify(${bodyJson}),`,
      `})`,
      '',
      `const data = await response.json()`,
      `console.log(data)`,
    ].join('\n')
  }
  return [
    `const response = await fetch('${url}', {`,
    `  method: 'POST',`,
    `  headers: {`,
    `    Authorization: \`Bearer \${process.env.${ctx.apiKeyEnv}}\`,`,
    `    'Content-Type': 'application/json',`,
    `  },`,
    `  body: JSON.stringify(${bodyJson}),`,
    `})`,
    '',
    `const data = await response.json()`,
    `console.log(data)`,
  ].join('\n')
}

export function buildMoonshotSearchSample(
  lang: Lang,
  ctx: SampleContext
): string {
  const url = `${ctx.baseUrl}${ctx.endpointPath}`
  const textQuery = 'bird routing daemon configuration'
  // The endpoint answers nine results unless the request caps it.
  const numResults = 5
  const bodyJson = JSON.stringify(
    { text_query: textQuery, num_results: numResults },
    null,
    2
  )

  if (lang === 'curl') {
    return [
      `curl ${url} \\`,
      `  -H "Authorization: Bearer $${ctx.apiKeyEnv}" \\`,
      `  -H "Content-Type: application/json" \\`,
      `  -d '${bodyJson.replaceAll('\n', '\n     ')}'`,
    ].join('\n')
  }
  if (lang === 'python') {
    return [
      'import requests',
      '',
      'response = requests.post(',
      `    "${url}",`,
      `    headers={"Authorization": "Bearer <YOUR_API_KEY>"},`,
      `    json={"text_query": "${textQuery}", "num_results": ${numResults}},`,
      ')',
      '',
      'for result in response.json()["search_results"]:',
      '    print(result["title"], result["url"])',
    ].join('\n')
  }
  if (lang === 'typescript') {
    return [
      `const response = await fetch('${url}', {`,
      `  method: 'POST',`,
      `  headers: {`,
      `    Authorization: \`Bearer \${process.env.${ctx.apiKeyEnv}}\`,`,
      `    'Content-Type': 'application/json',`,
      `  },`,
      `  body: JSON.stringify({ text_query: '${textQuery}', num_results: ${numResults} }),`,
      `})`,
      '',
      `const data = await response.json()`,
      `console.log(data.search_results)`,
    ].join('\n')
  }
  return [
    `const response = await fetch('${url}', {`,
    `  method: 'POST',`,
    `  headers: {`,
    `    Authorization: \`Bearer \${process.env.${ctx.apiKeyEnv}}\`,`,
    `    'Content-Type': 'application/json',`,
    `  },`,
    `  body: JSON.stringify({ text_query: '${textQuery}', num_results: ${numResults} }),`,
    `})`,
    '',
    `const data = await response.json()`,
    `console.log(data.search_results)`,
  ].join('\n')
}

export function buildMoonshotFetchSample(
  lang: Lang,
  ctx: SampleContext
): string {
  const url = `${ctx.baseUrl}${ctx.endpointPath}`
  const targetUrl = 'https://example.com'
  const bodyJson = JSON.stringify({ url: targetUrl }, null, 2)

  if (lang === 'curl') {
    return [
      `curl ${url} \\`,
      `  -H "Authorization: Bearer $${ctx.apiKeyEnv}" \\`,
      `  -H "Content-Type: application/json" \\`,
      `  -d '${bodyJson.replaceAll('\n', '\n     ')}'`,
      '# Responds with text/markdown, not JSON.',
    ].join('\n')
  }
  if (lang === 'python') {
    return [
      'import requests',
      '',
      'response = requests.post(',
      `    "${url}",`,
      `    headers={"Authorization": "Bearer <YOUR_API_KEY>"},`,
      `    json={"url": "${targetUrl}"},`,
      ')',
      '',
      'print(response.text)  # text/markdown, not JSON',
    ].join('\n')
  }
  if (lang === 'typescript') {
    return [
      `const response = await fetch('${url}', {`,
      `  method: 'POST',`,
      `  headers: {`,
      `    Authorization: \`Bearer \${process.env.${ctx.apiKeyEnv}}\`,`,
      `    'Content-Type': 'application/json',`,
      `  },`,
      `  body: JSON.stringify({ url: '${targetUrl}' }),`,
      `})`,
      '',
      '// Responds with text/markdown, not JSON.',
      'const markdown = await response.text()',
      'console.log(markdown)',
    ].join('\n')
  }
  return [
    `const response = await fetch('${url}', {`,
    `  method: 'POST',`,
    `  headers: {`,
    `    Authorization: \`Bearer \${process.env.${ctx.apiKeyEnv}}\`,`,
    `    'Content-Type': 'application/json',`,
    `  },`,
    `  body: JSON.stringify({ url: '${targetUrl}' }),`,
    `})`,
    '',
    '// Responds with text/markdown, not JSON.',
    'const markdown = await response.text()',
    'console.log(markdown)',
  ].join('\n')
}
