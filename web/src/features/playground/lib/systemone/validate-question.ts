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
/** One question, checked as `relay/systemone_validate.go` checks it. */
import { SYSTEM_ONE_LIMITS } from './contract'
import { isJsonObject } from './json'
import { SYSTEM_ONE_QUESTION_TYPES } from './model'
import { nestingDepth } from './nesting'
import { problem, type SystemOneProblem } from './problem'

export function validateQuestion(
  name: string,
  raw: unknown
): SystemOneProblem[] {
  if (!isJsonObject(raw)) {
    return [
      problem(
        ['questions', name],
        'A question must be an object.',
        'dict_type'
      ),
    ]
  }
  const base = ['questions', name]
  if (raw.type === undefined || raw.type === null) {
    return [problem([...base, 'type'], 'Field required', 'missing')]
  }
  if (typeof raw.type !== 'string') {
    return [problem([...base, 'type'], 'Type must be a string.', 'string_type')]
  }
  if (!(SYSTEM_ONE_QUESTION_TYPES as readonly string[]).includes(raw.type)) {
    return [
      problem(
        [...base, 'type'],
        "Type must be 'noul', 'choice', 'score' or 'box'.",
        'literal_error'
      ),
    ]
  }

  const problems: SystemOneProblem[] = []
  const criteria = raw.criteria
  const hasUsableInstructions =
    raw.instructions !== undefined &&
    raw.instructions !== null &&
    (typeof raw.instructions !== 'string' || raw.instructions.trim() !== '')

  switch (raw.type) {
    case 'choice': {
      if (criteria === undefined || criteria === null) {
        problems.push(
          problem([...base, 'criteria'], 'Field required', 'missing')
        )
        break
      }
      if (!isJsonObject(criteria)) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'Choices must be an object.',
            'dict_type'
          )
        )
        break
      }
      const count = Object.keys(criteria).length
      if (count === 0) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'At least one choice is required.',
            'too_short'
          )
        )
      }
      if (count > SYSTEM_ONE_LIMITS.choiceOptions) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'At most 255 choices are allowed.',
            'too_long'
          )
        )
      }
      break
    }
    case 'score': {
      if (criteria === undefined || criteria === null) {
        problems.push(
          problem([...base, 'criteria'], 'Field required', 'missing')
        )
        break
      }
      if (!Array.isArray(criteria)) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'Levels must be an array.',
            'list_type'
          )
        )
        break
      }
      if (criteria.length === 0) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'At least one level is required.',
            'too_short'
          )
        )
      }
      if (criteria.length > SYSTEM_ONE_LIMITS.scoreLevels) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'At most 10 levels are allowed.',
            'too_long'
          )
        )
      }
      break
    }
    case 'noul': {
      if (
        criteria !== undefined &&
        criteria !== null &&
        !isJsonObject(criteria)
      ) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'Criteria must be an object.',
            'dict_type'
          )
        )
      }
      if (
        (criteria === undefined || criteria === null) &&
        !hasUsableInstructions
      ) {
        problems.push(
          problem(
            base,
            'A noul question needs instructions or criteria.',
            'value_error'
          )
        )
      }
      break
    }
    case 'box': {
      if (!hasUsableInstructions) {
        problems.push(
          problem([...base, 'instructions'], 'Field required', 'missing')
        )
      }
      break
    }
  }

  if (nestingDepth(raw.instructions) > SYSTEM_ONE_LIMITS.nestingDepth) {
    problems.push(
      problem(
        [...base, 'instructions'],
        'Nesting exceeds the maximum of 64 levels.',
        'too_deep'
      )
    )
  }
  if (nestingDepth(criteria) > SYSTEM_ONE_LIMITS.nestingDepth) {
    problems.push(
      problem(
        [...base, 'criteria'],
        'Nesting exceeds the maximum of 64 levels.',
        'too_deep'
      )
    )
  }
  return problems
}
