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
import type { DecisionProtocol } from '@/lib/decision-protocols'

import {
  isJsonObject,
  parseAnswered,
  type SystemOneJsonObject,
  type SystemOneQuestion,
} from './systemone-schema'

export type NativeProtocol = Exclude<DecisionProtocol, 'systemone'>
export type DecisionDraft = {
  model: string
  text: string
  images: string[]
  questions: SystemOneQuestion[]
}

function openAIQuestion(question: SystemOneQuestion) {
  const values = { name: question.name, instructions: question.instructions }
  switch (question.type) {
    case 'choice':
      return {
        ...values,
        type: question.type,
        choices: question.options.map((option) => ({
          value: option.name,
          description: option.description,
        })),
      }
    case 'score':
      return {
        ...values,
        type: question.type,
        levels: question.levels.map((label) => ({ label })),
      }
    case 'noul':
      return { ...values, type: 'predicate' }
    case 'box':
      throw new Error('Unsupported question type')
  }
}

function geminiQuestion(question: SystemOneQuestion) {
  const values = { instructions: question.instructions, type: question.type }
  switch (question.type) {
    case 'choice':
      return {
        ...values,
        criteria: Object.fromEntries(
          question.options.map((option) => [
            option.name,
            option.description ?? option.name,
          ])
        ),
      }
    case 'score':
      return { ...values, criteria: question.levels }
    case 'noul':
      return {
        ...values,
        criteria:
          question.trueCriteria || question.falseCriteria
            ? {
                true_description: question.trueCriteria,
                false_description: question.falseCriteria,
              }
            : undefined,
      }
    case 'box':
      throw new Error('Unsupported question type')
  }
}

export function decisionDocument(
  protocol: NativeProtocol,
  draft: DecisionDraft
): SystemOneJsonObject {
  const { model, text, images, questions } = draft
  if (protocol === 'openai_decisions') {
    const content = [
      { type: 'input_text', text },
      ...images.map((image_url) => ({ type: 'input_image', image_url })),
    ]
    return {
      model,
      input: images.length ? [{ role: 'user', content }] : text,
      questions: questions.map(openAIQuestion),
    }
  }
  const blocks = images.map((uri) => ({
    type: 'image',
    mime_type: uri.slice(5, uri.indexOf(';')),
    data: uri.slice(uri.indexOf(',') + 1),
  }))
  return {
    model,
    input: images.length ? [{ type: 'text', text }, ...blocks] : text,
    questions: Object.fromEntries(
      questions.map((question) => [question.name, geminiQuestion(question)])
    ),
  }
}

function displayAnswer(answer: SystemOneJsonObject) {
  if (answer.type === 'predicate') return { ...answer, type: 'noul' }
  const entries = Array.isArray(answer.probabilities)
    ? answer.probabilities.filter(isJsonObject)
    : []
  const probabilities = Object.fromEntries(
    entries.map((item) => [JSON.stringify(item.value), item.probability])
  )
  if (answer.type === 'score') {
    return {
      ...answer,
      probabilities,
      legend: Object.fromEntries(
        entries.map((item) => [String(item.value), item.label])
      ),
    }
  }
  return { ...answer, probabilities, choice: JSON.stringify(answer.choice) }
}

export function decisionResult(body: unknown, document: SystemOneJsonObject) {
  if (!isJsonObject(body)) return null
  if (!Array.isArray(body.answers)) {
    const usage = isJsonObject(body.usage) ? body.usage : {}
    return parseAnswered(
      {
        ...body,
        usage: {
          input_tokens: usage.total_input_tokens,
          output_tokens: usage.total_output_tokens,
        },
      },
      document
    )
  }
  const questions = Array.isArray(document.questions) ? document.questions : []
  const answers = new Map<string, unknown>()
  const submitted = new Map<string, unknown>()
  for (const [index, answer] of body.answers.entries()) {
    if (!isJsonObject(answer)) continue
    const question: unknown = questions[index]
    const name = [index + 1, answer.name].join(' ').trim()
    answers.set(name, displayAnswer(answer))
    if (isJsonObject(question)) {
      submitted.set(name, {
        instructions: question.instructions,
        type: question.type,
        criteria: question.levels,
      })
    }
  }
  return parseAnswered(
    { ...body, answers: Object.fromEntries(answers) },
    { questions: Object.fromEntries(submitted) }
  )
}

export function readImage(file: File, signal: AbortSignal): Promise<string> {
  signal.throwIfAborted()
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    const cancel = () => reader.abort()
    signal.addEventListener('abort', cancel, { once: true })
    reader.addEventListener(
      'loadend',
      () => signal.removeEventListener('abort', cancel),
      { once: true }
    )
    reader.addEventListener('abort', () => reject(signal.reason), {
      once: true,
    })
    reader.addEventListener('error', () => reject(reader.error), { once: true })
    reader.addEventListener('load', () => resolve(String(reader.result)), {
      once: true,
    })
    reader.readAsDataURL(file)
  })
}

export async function inlineAssets(
  document: SystemOneJsonObject,
  parts: { part: string; file: File }[],
  signal: AbortSignal
) {
  if (!parts.length || !isJsonObject(document.assets)) return document
  const assets = { ...document.assets }
  for (const [name, asset] of Object.entries(assets)) {
    if (!isJsonObject(asset)) continue
    const file = parts.find((entry) => entry.part === asset.part)?.file
    if (!file) continue
    const url = await readImage(file, signal)
    assets[name] = {
      type: 'image',
      format: file.type.split('/')[1],
      data_base64: url.slice(url.indexOf(',') + 1),
    }
  }
  return { ...document, assets }
}
