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
import type { KeyboardEvent } from 'react'

import type { JsonCodeEditorProps } from '../json-code-editor'

type TextareaProps = Pick<
  HTMLTextAreaElement,
  'value' | 'selectionStart' | 'selectionEnd'
>

export type JsonValidationState = {
  isValid: boolean
  messageKey: 'JSON' | 'Invalid JSON'
}

export type JsonFormatResult = {
  didFormat: boolean
  value: string
}

export type CursorLocation = {
  line: number
  column: number
}

type ScrollSource = {
  scrollTop: number
}

type TransformLayer = {
  style: Pick<CSSStyleDeclaration, 'transform'>
}

type ScrollLayers = {
  lineNumberLayer: TransformLayer
}

type RequestFrame = (callback: () => void) => number

export type ScrollLayerSynchronizer = {
  cancel: () => void
  sync: () => void
}

export function getJsonValidationState(value: string): JsonValidationState {
  const trimmed = value.trim()
  if (!trimmed) {
    return { isValid: true, messageKey: 'JSON' }
  }

  try {
    JSON.parse(trimmed)
    return { isValid: true, messageKey: 'JSON' }
  } catch {
    return { isValid: false, messageKey: 'Invalid JSON' }
  }
}

export function formatJsonDraft(value: string): JsonFormatResult {
  const trimmed = value.trim()
  if (!trimmed) {
    return { didFormat: false, value }
  }

  try {
    return {
      didFormat: true,
      value: JSON.stringify(JSON.parse(trimmed), null, 2),
    }
  } catch {
    return { didFormat: false, value }
  }
}

export function getCursorLocation(
  value: string,
  selectionStart: number
): CursorLocation {
  const boundedSelectionStart = Math.min(
    Math.max(selectionStart, 0),
    value.length
  )
  const linesBeforeCursor = value.slice(0, boundedSelectionStart).split('\n')
  const currentLine = linesBeforeCursor.at(-1) ?? ''

  return {
    line: linesBeforeCursor.length,
    column: currentLine.length + 1,
  }
}

export function createScrollLayerSynchronizer(
  source: ScrollSource,
  layers: ScrollLayers,
  requestFrame: RequestFrame = window.requestAnimationFrame
): ScrollLayerSynchronizer {
  let frame: number | undefined

  return {
    cancel: () => {
      if (frame !== undefined) window.cancelAnimationFrame(frame)
      frame = undefined
    },
    sync: () => {
      if (frame !== undefined) {
        return
      }

      frame = requestFrame(() => {
        frame = undefined
        layers.lineNumberLayer.style.transform = `translate3d(0, -${source.scrollTop}px, 0)`
      })
    },
  }
}

const pairs = new Map([
  ['{', '}'],
  ['[', ']'],
  ['"', '"'],
])

function pairInput(input: HTMLTextAreaElement, key: string): boolean {
  if (!pairs.has(key) && key !== ']' && key !== '}') return false
  const { value, selectionStart: start, selectionEnd: end } = input
  const prefix = value.slice(0, start).replaceAll(/\\./g, '')
  if (prefix.endsWith('\\')) return false
  const inside = (prefix.match(/"/g)?.length ?? 0) % 2 === 1
  if (inside && key !== '"') return false
  if (
    start === end &&
    value[start] === key &&
    (key === '}' || key === ']' || inside)
  ) {
    input.setSelectionRange(start + 1, start + 1)
    return true
  }
  const close = pairs.get(key)
  if (!close || inside) return false
  input.setRangeText(`${key}${value.slice(start, end)}${close}`, start, end)
  input.setSelectionRange(start + 1, end + 1)
  return true
}

export function editDuringLoad(
  event: KeyboardEvent<HTMLTextAreaElement>,
  props: Pick<
    JsonCodeEditorProps,
    'disabled' | 'allowMultiple' | 'onChange'
  > & { onCursorChange: (position: CursorLocation) => void }
): void {
  if (
    event.nativeEvent.isComposing ||
    (event.shiftKey && (event.key === 'Tab' || event.key === 'Enter')) ||
    event.altKey ||
    event.ctrlKey ||
    event.metaKey ||
    props.disabled
  ) {
    return
  }
  const input = event.currentTarget
  const { value, selectionStart, selectionEnd } = input
  if (event.key === 'Tab') {
    event.preventDefault()
    input.setRangeText('  ', selectionStart, selectionEnd, 'end')
  } else if (event.key === 'Enter') {
    const next = props.allowMultiple
      ? newlineInString(input)
      : applyJsonSmartEnter(value, selectionStart, selectionEnd)
    if (!next) return
    event.preventDefault()
    input.value = next.value
    input.setSelectionRange(next.selectionStart, next.selectionEnd)
  } else if (pairInput(input, event.key)) {
    event.preventDefault()
  } else return
  if (input.value !== value) props.onChange(input.value)
  props.onCursorChange(getCursorLocation(input.value, input.selectionStart))
}

export function applyJsonSmartEnter(
  value: string,
  selectionStart: number,
  selectionEnd: number
): TextareaProps | undefined {
  const before = value.slice(0, selectionStart)
  const after = value.slice(selectionEnd)
  const indent = getLineIndent(value, selectionStart)
  const previousChar = before.trimEnd().at(-1)
  const nextChar = after.trimStart().at(0)
  const shouldNest = previousChar === '{' || previousChar === '['
  const shouldClose =
    (previousChar === '{' && nextChar === '}') ||
    (previousChar === '[' && nextChar === ']')

  if (shouldNest && shouldClose) {
    const innerIndent = `${indent}  `
    const insert = `\n${innerIndent}\n${indent}`
    const nextSelection = selectionStart + 1 + innerIndent.length

    return {
      value: `${before}${insert}${after}`,
      selectionStart: nextSelection,
      selectionEnd: nextSelection,
    }
  }

  if (!indent && !shouldNest) {
    return undefined
  }

  const nextIndent = shouldNest ? `${indent}  ` : indent
  const insert = `\n${nextIndent}`
  const nextSelection = selectionStart + insert.length

  return {
    value: `${before}${insert}${after}`,
    selectionStart: nextSelection,
    selectionEnd: nextSelection,
  }
}

function getLineIndent(value: string, cursor: number): string {
  const lineStart = value.lastIndexOf('\n', cursor - 1) + 1

  return value.slice(lineStart, cursor).match(/^\s*/)?.[0] ?? ''
}

// Inside one JSON string a line break is always an escaped `\n`, so Enter can
// keep the caret's indentation without leaving an unescaped line in the draft.
function newlineInString(props: TextareaProps): TextareaProps {
  const indent = getLineIndent(props.value, props.selectionStart)
  const insert = `\\n${indent}`
  return {
    value:
      props.value.slice(0, props.selectionStart) +
      insert +
      props.value.slice(props.selectionEnd),
    selectionStart: props.selectionStart + insert.length,
    selectionEnd: props.selectionStart + insert.length,
  }
}
