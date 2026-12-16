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
/** The token estimate the context checks are made against. */

/** The unknown-weight estimator `tokenkit.EstimateFamily` uses. */
const ESTIMATOR_WEIGHTS = {
  word: 1.02,
  number: 1.55,
  cjk: 0.85,
  symbol: 0.4,
  math: 2.68,
  url: 1.0,
  at: 2.0,
  emoji: 2.12,
  newline: 0.5,
  space: 0.42,
} as const

function isCjk(code: number): boolean {
  return (
    (code >= 0x3040 && code <= 0x30ff) ||
    (code >= 0xac00 && code <= 0xd7a3) ||
    (code >= 0x4e00 && code <= 0x9fff) ||
    (code >= 0x3400 && code <= 0x4dbf)
  )
}

function isEmoji(code: number): boolean {
  return (
    (code >= 0x1f300 && code <= 0x1f9ff) ||
    (code >= 0x2600 && code <= 0x26ff) ||
    (code >= 0x2700 && code <= 0x27bf) ||
    (code >= 0x1fa00 && code <= 0x1faff)
  )
}

function isMathSymbol(code: number): boolean {
  return (
    (code >= 0x2200 && code <= 0x22ff) ||
    (code >= 0x2a00 && code <= 0x2aff) ||
    (code >= 0x1d400 && code <= 0x1d7ff)
  )
}

function isUrlDelimiter(character: string): boolean {
  return '/:?&=;#%'.includes(character)
}

export function estimateTokens(text: string): number {
  const w = ESTIMATOR_WEIGHTS
  let count = 0
  let run: 'latin' | 'number' | null = null
  for (const character of text) {
    const code = character.codePointAt(0) ?? 0
    if (/\s/u.test(character)) {
      run = null
      count += character === '\n' || character === '\t' ? w.newline : w.space
      continue
    }
    if (isCjk(code)) {
      run = null
      count += w.cjk
      continue
    }
    if (isEmoji(code)) {
      run = null
      count += w.emoji
      continue
    }
    if (/[\p{L}\p{N}]/u.test(character)) {
      const next = /\p{N}/u.test(character) ? 'number' : 'latin'
      if (run !== next) {
        count += next === 'number' ? w.number : w.word
        run = next
      }
      continue
    }
    run = null
    if (isMathSymbol(code)) count += w.math
    else if (character === '@') count += w.at
    else if (isUrlDelimiter(character)) count += w.url
    else count += w.symbol
  }
  return Math.ceil(count)
}
