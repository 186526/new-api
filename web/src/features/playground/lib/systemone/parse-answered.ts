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
/**
 * Reading a decision response: `{model, answers, usage}`, ordered by the
 * questions the request was submitted with.
 */
import { parseAnswer, type SystemOneAnswer } from './decision-answer'
import { isJsonObject, type SystemOneJsonObject } from './json'

export type SystemOneAnswerEntry = {
  name: string
  answer: SystemOneAnswer
  /** The instruction the submitted question carried, as text. */
  instructions?: string
  /** The number of score levels the submitted question's criteria named. */
  levelCount?: number
  /** The option names the submitted Choice question's criteria named. */
  choiceOptions?: readonly string[]
}

export type SystemOneAnswered = {
  model: string
  answers: SystemOneAnswerEntry[]
  inputTokens: number
  outputTokens: number
}

/**
 * The instruction a submitted question carried, as one line of text. A string
 * is kept as written; a structure is written back as JSON so no field is lost.
 */
function instructionText(value: unknown): string | undefined {
  if (typeof value === 'string') return value.trim() ? value : undefined
  if (value === undefined || value === null) return undefined
  if (isJsonObject(value) || Array.isArray(value)) return JSON.stringify(value)
  return String(value)
}

type SubmittedQuestion = {
  instructions?: string
  levelCount?: number
  choiceOptions?: readonly string[]
}

/** Reads what the submitted document says about one question, by name. */
function submittedQuestions(
  document: SystemOneJsonObject | undefined
): Map<string, SubmittedQuestion> | null {
  if (!document || !isJsonObject(document.questions)) return null
  const questions = new Map<string, SubmittedQuestion>()
  for (const [name, raw] of Object.entries(document.questions)) {
    if (!isJsonObject(raw)) {
      questions.set(name, {})
      continue
    }
    const question: SubmittedQuestion = {}
    const instructions = instructionText(raw.instructions)
    if (instructions !== undefined) question.instructions = instructions
    if (Array.isArray(raw.criteria)) question.levelCount = raw.criteria.length
    // A Choice response may score only some of the options; the names the
    // question was submitted with are what the card fills the gaps from.
    if (raw.type === 'choice' && isJsonObject(raw.criteria)) {
      question.choiceOptions = Object.keys(raw.criteria)
    }
    questions.set(name, question)
  }
  return questions
}

/**
 * Reads a successful decision response: `{model, answers, usage}`. An answer
 * whose shape this build does not know is skipped rather than shown wrong.
 *
 * `document` is the request document as it was submitted. When it is passed,
 * the answers are listed in the order its questions were written, and each
 * carries the instruction, score range and choice option names that were sent —
 * so an answer is still read against its own question after the draft has been
 * edited. An answer the submitted document does not name is appended, not
 * dropped.
 */
export function parseAnswered(
  body: unknown,
  document?: SystemOneJsonObject
): SystemOneAnswered | null {
  if (!isJsonObject(body) || !isJsonObject(body.answers)) return null
  const submitted = submittedQuestions(document)
  const names = new Set(Object.keys(body.answers))
  const answered = new Set<string>()
  const ordered: string[] = []
  for (const name of submitted?.keys() ?? []) {
    if (names.has(name)) {
      ordered.push(name)
      answered.add(name)
    }
  }
  for (const name of names) {
    if (!answered.has(name)) ordered.push(name)
  }

  const answers: SystemOneAnswerEntry[] = []
  for (const name of ordered) {
    const answer = parseAnswer(body.answers[name])
    if (!answer) continue
    const entry: SystemOneAnswerEntry = { name, answer }
    const question = submitted?.get(name)
    if (question?.instructions !== undefined) {
      entry.instructions = question.instructions
    }
    if (answer.type === 'score' && question?.levelCount !== undefined) {
      entry.levelCount = question.levelCount
    }
    if (answer.type === 'choice' && question?.choiceOptions) {
      entry.choiceOptions = question.choiceOptions
    }
    answers.push(entry)
  }

  const usage = isJsonObject(body.usage) ? body.usage : {}
  return {
    model: typeof body.model === 'string' ? body.model : '',
    answers,
    inputTokens:
      typeof usage.input_tokens === 'number' ? usage.input_tokens : 0,
    outputTokens:
      typeof usage.output_tokens === 'number' ? usage.output_tokens : 0,
  }
}
