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
 * The request half of the System One contract: the visual question model, its
 * conversion to and from the JSON document the relay accepts, and the checks
 * `relay/systemone_validate.go` applies before forwarding a request.
 *
 * The models live in `model`, the document readers in `json` and `state`, the
 * two conversions in `visual-to-document` and `document-to-visual`, the checks
 * in `validate-*`, and the response readers in `decision-answer`,
 * `parse-answered` and `box-image`. This file names the exports the rest of the
 * playground imports; the modules also export the helpers they share.
 */
export {
  SYSTEM_ONE_IMAGES_HEADER,
  SYSTEM_ONE_LONG_CONTEXT_HEADER,
  SYSTEM_ONE_LIMITS,
  SYSTEM_ONE_REQUEST_PART,
} from './contract'
export { levelFromName, type SystemOneAnswer } from './decision-answer'
export { documentToVisual } from './document-to-visual'
export { resolveQuestionImageParts, submittedImagePart } from './box-image'
export {
  isJsonObject,
  parseDocumentJson,
  type SystemOneJsonObject,
} from './json'
export { emptyQuestion, visualModelProblems } from './model-edit'
export {
  SYSTEM_ONE_QUESTION_TYPES,
  type SystemOneChoiceOption,
  type SystemOneQuestion,
  type SystemOneQuestionType,
  type SystemOneState,
  type SystemOneVisualAsset,
  type SystemOneVisualModel,
  type VisualConversion,
} from './model'
export {
  parseAnswered,
  type SystemOneAnswerEntry,
  type SystemOneAnswered,
} from './parse-answered'
export { documentParts, systemOneProblems } from './parts'
export { SYSTEM_ONE_PRESETS } from './presets'
export {
  problemText,
  problemsByName,
  type SystemOneProblem,
  type SystemOneTranslator,
} from './problem'
export { stateFromText, stateToText } from './state'
export { validateSystemOneDocument } from './validate-document'
export { visualToDocument } from './visual-to-document'
