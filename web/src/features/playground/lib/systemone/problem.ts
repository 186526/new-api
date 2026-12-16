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
/** A field a request would be refused for, and reading it back in a locale. */

export type SystemOneProblem = {
  /** Field path the relay uses, without its leading "body". */
  loc: (string | number)[]
  /** The English source text; `problemText` renders it in the interface language. */
  message: string
  type: string
  /** Values the message names, such as the part name it repeats. */
  values?: Record<string, string>
}

/** Builds one problem, leaving `values` out when it names none. */
export function problem(
  loc: (string | number)[],
  message: string,
  type: string,
  values?: Record<string, string>
): SystemOneProblem {
  return { loc, message, type, ...(values ? { values } : {}) }
}

/** The translation function `problemText` renders through. */
export type SystemOneTranslator = (
  key: string,
  values?: Record<string, string>
) => string

/**
 * Renders one problem in the interface language. Messages come from two
 * places — this module's own checks and the relay's 422 `msg` — and both are
 * English source text, so both are looked up as translation keys. A message a
 * locale does not carry yet falls back to the text itself.
 */
export function problemText(
  problem: SystemOneProblem,
  t: SystemOneTranslator
): string {
  return t(problem.message, problem.values)
}

/** Groups problems by the question or asset name each one names. */
export function problemsByName(
  problems: SystemOneProblem[],
  head: 'questions' | 'assets'
): Map<string, SystemOneProblem[]> {
  const grouped = new Map<string, SystemOneProblem[]>()
  for (const item of problems) {
    const [field, name] = item.loc
    if (field !== head || typeof name !== 'string') continue
    const messages = grouped.get(name.trim()) ?? []
    messages.push(item)
    grouped.set(name.trim(), messages)
  }
  return grouped
}
