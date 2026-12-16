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
/** One asset, checked as the relay's multipart folding checks it. */
import { SYSTEM_ONE_REQUEST_PART } from './contract'
import { isJsonObject } from './json'
import { problem, type SystemOneProblem } from './problem'

export function validateAsset(name: string, raw: unknown): SystemOneProblem[] {
  if (!isJsonObject(raw)) {
    return [
      problem(['assets', name], 'An asset must be an object.', 'dict_type'),
    ]
  }
  const base = ['assets', name]
  const problems: SystemOneProblem[] = []
  if (raw.type !== undefined && raw.type !== null && raw.type !== 'image') {
    problems.push(
      problem([...base, 'type'], "Type must be 'image'.", 'literal_error')
    )
  }
  const hasData = raw.data_base64 !== undefined && raw.data_base64 !== null
  const hasPart = raw.part !== undefined && raw.part !== null && raw.part !== ''
  if (
    hasPart &&
    typeof raw.part === 'string' &&
    raw.part.trim() === SYSTEM_ONE_REQUEST_PART
  ) {
    // Whichever editor wrote the document, the multipart body would carry two
    // `request` parts, and the relay reads the first as the document.
    problems.push(
      problem(
        [...base, 'part'],
        '"{{part}}" is reserved for the document. Use another part name.',
        'value_error',
        { part: SYSTEM_ONE_REQUEST_PART }
      )
    )
  }
  if (hasData) {
    if (raw.format === undefined || raw.format === null) {
      problems.push(problem([...base, 'format'], 'Field required', 'missing'))
    } else if (
      typeof raw.format !== 'string' ||
      !['png', 'jpg', 'jpeg'].includes(raw.format)
    ) {
      problems.push(
        problem(
          [...base, 'format'],
          "Format must be 'png', 'jpg' or 'jpeg'.",
          'literal_error'
        )
      )
    }
  } else if (!hasPart) {
    problems.push(
      problem(base, 'An asset needs data_base64 or part.', 'value_error')
    )
  }
  return problems
}
