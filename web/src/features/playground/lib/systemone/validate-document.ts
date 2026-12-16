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
/** A whole request document, checked before it is sent. */
import { validateContextBudget } from './context-budget'
import { SYSTEM_ONE_IMAGES_HEADER, SYSTEM_ONE_LIMITS } from './contract'
import { isJsonObject, type SystemOneJsonObject } from './json'
import { nestingDepth } from './nesting'
import { problem, type SystemOneProblem } from './problem'
import { validateAsset } from './validate-asset'
import { validateQuestion } from './validate-question'

/**
 * Checks a request document as `relay/systemone_validate.go` does, so the
 * builder reports a field before the request is sent. The relay still
 * validates what it receives; this is the same rules read a second time.
 */
export function validateSystemOneDocument(
  document: SystemOneJsonObject,
  options: { longContext: boolean; imagesEnabled: boolean }
): SystemOneProblem[] {
  const problems: SystemOneProblem[] = []

  if (typeof document.model !== 'string' || !document.model.trim()) {
    problems.push(problem(['model'], 'Select a model.', 'missing'))
  }

  const state = document.state
  if (state === undefined || state === null) {
    problems.push(problem(['state'], 'State is required.', 'missing'))
  } else if (
    typeof state !== 'string' &&
    !Array.isArray(state) &&
    !isJsonObject(state)
  ) {
    problems.push(
      problem(
        ['state'],
        'State must be a string, an object or an array.',
        'type_error'
      )
    )
  } else if (nestingDepth(state) > SYSTEM_ONE_LIMITS.nestingDepth) {
    problems.push(
      problem(
        ['state'],
        'Nesting exceeds the maximum of 64 levels.',
        'too_deep'
      )
    )
  }

  const questionNames: string[] = []
  if (document.questions === undefined || document.questions === null) {
    problems.push(
      problem(['questions'], 'At least one question is required.', 'missing')
    )
  } else if (!isJsonObject(document.questions)) {
    problems.push(
      problem(['questions'], 'Questions must be an object.', 'dict_type')
    )
  } else if (Object.keys(document.questions).length === 0) {
    problems.push(
      problem(['questions'], 'At least one question is required.', 'too_short')
    )
  } else {
    for (const [name, raw] of Object.entries(document.questions)) {
      questionNames.push(name)
      problems.push(...validateQuestion(name, raw))
    }
  }

  let assetCount = 0
  if (document.assets !== undefined && document.assets !== null) {
    if (!isJsonObject(document.assets)) {
      problems.push(
        problem(['assets'], 'Assets must be an object.', 'dict_type')
      )
    } else {
      assetCount = Object.keys(document.assets).length
      for (const [name, raw] of Object.entries(document.assets)) {
        problems.push(...validateAsset(name, raw))
      }
    }
  }

  if (!options.imagesEnabled) {
    if (assetCount > 0) {
      problems.push(
        problem(
          ['assets'],
          '{{header}} must be true to send assets.',
          'header_missing',
          { header: SYSTEM_ONE_IMAGES_HEADER }
        )
      )
    }
    if (hasBoxQuestion(document.questions)) {
      problems.push(
        problem(
          ['questions'],
          '{{header}} must be true to ask a box question.',
          'header_missing',
          { header: SYSTEM_ONE_IMAGES_HEADER }
        )
      )
    }
  }

  if (problems.length > 0) return problems
  return validateContextBudget(document, questionNames, options.longContext)
}

function hasBoxQuestion(questions: unknown): boolean {
  if (!isJsonObject(questions)) return false
  return Object.values(questions).some(
    (question) => isJsonObject(question) && question.type === 'box'
  )
}
