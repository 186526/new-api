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
import { cleanup, render } from '@testing-library/react'
import { afterEach, describe, expect, test } from 'vitest'

import { CodeBlockEditor } from '../code-block'

afterEach(() => {
  cleanup()
})

function editorTree(value: string) {
  // A fresh inline onKeyDown per call mirrors PlaygroundMessageEditor, which
  // recreates its handler on every keystroke-driven render.
  return (
    <CodeBlockEditor
      ariaLabel='Edit message'
      language='javascript'
      onChange={() => undefined}
      onKeyDown={() => undefined}
      value={value}
    />
  )
}

describe('CodeBlockEditor', () => {
  test('does not add a second vertical inset to the line-number gutter for multiline source', () => {
    const { getByRole } = render(
      <CodeBlockEditor
        ariaLabel='Plugin source'
        autoFocus={false}
        language='javascript'
        onChange={() => undefined}
        value={'2\n1\n1'}
      />
    )

    const editor = getByRole('textbox', { name: 'Plugin source' })

    expect(editor).toHaveClass('monaco-editor-input')
    expect(editor).toHaveTextContent('2 1 1')
  })

  test('keeps the same editor instance when value and onKeyDown change on rerender', () => {
    const { rerender } = render(editorTree('h'))

    const contentBefore = document.querySelector('.monaco-editor-facade')
    expect(contentBefore).not.toBeNull()

    rerender(editorTree('hi'))

    const contentAfter = document.querySelector('.monaco-editor-facade')
    // A new handler identity in the parent must not remount the editor and
    // reset its selection while the user types.
    expect(contentAfter).toBe(contentBefore)
    expect(contentAfter?.querySelector('textarea')).toHaveValue('hi')
  })
})
