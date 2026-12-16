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
/** Editing the visual model, and the checks a document cannot express. */
import type {
  SystemOneQuestion,
  SystemOneQuestionType,
  SystemOneVisualModel,
} from './model'
import { problem, type SystemOneProblem } from './problem'

/** An empty question of the given type, named as the caller asks. */
export function emptyQuestion(
  type: SystemOneQuestionType,
  name: string
): SystemOneQuestion {
  switch (type) {
    case 'noul':
      return { name, type }
    case 'choice':
      return {
        name,
        type,
        options: [
          { name: 'yes', description: '' },
          { name: 'no', description: '' },
        ],
      }
    case 'score':
      return { name, type, levels: ['low', 'medium', 'high'] }
    case 'box':
      return { name, type }
  }
}

/**
 * Checks the visual model for the things a document cannot express: two
 * questions sharing a name would collapse into one key, and two assets sharing
 * a name or a part would make the body ambiguous.
 *
 * A blank question name carries no second path segment, so its message stays in
 * the global alert: the builder looks a question's messages up by name, and
 * there is no name to look up.
 */
export function visualModelProblems(
  model: SystemOneVisualModel
): SystemOneProblem[] {
  const problems: SystemOneProblem[] = []
  const questionNames = new Set<string>()
  for (const question of model.questions) {
    const name = question.name.trim()
    if (!name) {
      problems.push(
        problem(['questions'], 'Every question needs a name.', 'value_error')
      )
    } else if (questionNames.has(name)) {
      problems.push(
        problem(
          ['questions', name],
          'Two questions share one name.',
          'value_error'
        )
      )
    }
    questionNames.add(name)
  }

  const assetNames = new Set<string>()
  const parts = new Set<string>()
  for (const asset of model.assets) {
    const name = asset.name.trim()
    if (!name) {
      problems.push(
        problem(['assets'], 'Every asset needs a name.', 'value_error')
      )
    } else if (assetNames.has(name)) {
      problems.push(
        problem(['assets', name], 'Two assets share one name.', 'value_error')
      )
    }
    const part = asset.part.trim()
    if (!part) {
      problems.push(
        problem(
          ['assets', name],
          'Every asset needs a part name.',
          'value_error'
        )
      )
    } else if (parts.has(part)) {
      problems.push(
        problem(
          ['assets', name],
          'Two assets share one part name.',
          'value_error'
        )
      )
    }
    assetNames.add(name)
    parts.add(part)
  }
  return problems
}
