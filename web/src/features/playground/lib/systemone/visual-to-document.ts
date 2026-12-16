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
/** Writing the visual model back out as the request document. */
import type { SystemOneJsonObject } from './json'
import type { SystemOneQuestion, SystemOneVisualModel } from './model'
import { stateValue } from './state'

/**
 * Writes one question back to the document. Every field the builder holds is
 * written, including one the user cleared: a visual edit keeps an explicitly
 * empty `instructions` and an empty choice description as `''`, so the
 * document does not silently lose a key on its way through the builder.
 */
function questionToDocument(question: SystemOneQuestion): SystemOneJsonObject {
  const document: SystemOneJsonObject = { type: question.type }
  if (question.instructions !== undefined) {
    document.instructions = question.instructions
  }

  switch (question.type) {
    case 'noul': {
      const criteria: SystemOneJsonObject = {}
      if (question.trueCriteria !== undefined) {
        criteria.true = question.trueCriteria
      }
      if (question.falseCriteria !== undefined) {
        criteria.false = question.falseCriteria
      }
      if (Object.keys(criteria).length > 0 || question.hasCriteria) {
        document.criteria = criteria
      }
      break
    }
    case 'choice':
      document.criteria = Object.fromEntries(
        question.options.map((option) => [
          option.name,
          option.description ?? null,
        ])
      )
      break
    case 'score':
      document.criteria = [...question.levels]
      break
    case 'box':
      break
  }
  return document
}

/** Builds the document the relay receives, from the visual model. */
export function visualToDocument(
  model: SystemOneVisualModel
): SystemOneJsonObject {
  const questions: SystemOneJsonObject = {}
  for (const question of model.questions) {
    questions[question.name] = questionToDocument(question)
  }
  const document: SystemOneJsonObject = {
    model: model.model,
    state: stateValue(model.state),
    questions,
  }
  if (model.assets.length > 0) {
    document.assets = Object.fromEntries(
      model.assets.map((asset) => [asset.name, { part: asset.part }])
    )
  }
  return document
}
