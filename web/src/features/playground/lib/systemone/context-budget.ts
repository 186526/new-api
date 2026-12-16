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
/** The context budget one request may spend, per request and per question. */
import { SYSTEM_ONE_LIMITS } from './contract'
import { estimateTokens } from './estimate-tokens'
import { isJsonObject, type SystemOneJsonObject } from './json'
import { problem, type SystemOneProblem } from './problem'

export function validateContextBudget(
  document: SystemOneJsonObject,
  questionNames: string[],
  longContext: boolean
): SystemOneProblem[] {
  const perRequest = longContext
    ? SYSTEM_ONE_LIMITS.longContextTokens
    : SYSTEM_ONE_LIMITS.requestContextTokens
  const perQuestion = longContext
    ? SYSTEM_ONE_LIMITS.longContextTokens
    : SYSTEM_ONE_LIMITS.perQuestionContextTokens

  const stateTokens = estimateTokens(JSON.stringify(document.state ?? null))
  const questions = isJsonObject(document.questions) ? document.questions : {}
  let total = stateTokens
  let widest = 0
  for (const name of questionNames) {
    const tokens = estimateTokens(JSON.stringify(questions[name] ?? null))
    total += tokens
    if (tokens > widest) widest = tokens
  }

  if (total > perRequest) {
    return [
      problem(
        [],
        "The request is longer than the model's context length, so it was not sent.",
        'max_tokens_exceeded'
      ),
    ]
  }
  if (stateTokens + widest > perQuestion) {
    return [
      problem(
        ['questions'],
        'State plus one question is longer than the per-question context length.',
        'max_tokens_exceeded'
      ),
    ]
  }
  return []
}
