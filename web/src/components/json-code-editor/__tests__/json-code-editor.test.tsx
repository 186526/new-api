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
import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, expect, test, vi } from 'vitest'

import { JsonCodeEditor } from '../../json-code-editor'

function Draft(props: { initial: string; allowMultiple?: boolean }) {
  const [value, setValue] = useState(props.initial)
  return (
    <form aria-label='Form'>
      <JsonCodeEditor
        name='draft'
        value={value}
        onChange={setValue}
        ariaLabel='Draft'
        allowMultiple={props.allowMultiple}
      />
    </form>
  )
}

describe('JsonCodeEditor component', () => {
  test('submits the complete multiline draft with the cursor inside a nested object', async () => {
    const user = userEvent.setup()
    render(<Draft initial='{}' />)
    const editor = screen.getByRole<HTMLTextAreaElement>('textbox', {
      name: 'Draft',
    })
    editor.focus()
    editor.setSelectionRange(1, 1)
    await user.keyboard('{Enter}')
    expect(editor).toHaveValue('{\n  \n}')
    expect(editor.selectionStart).toBe(4)
    expect(screen.getByText('2:3')).toBeVisible()
    const form = screen.getByRole<HTMLFormElement>('form', { name: 'Form' })
    expect(new FormData(form).get('draft')).toBe('{\n  \n}')
  })

  test('inserts an escaped line break into a Hook draft without handling IME confirmation', async () => {
    const user = userEvent.setup()
    render(<Draft initial='"script"' allowMultiple />)
    const editor = screen.getByRole<HTMLTextAreaElement>('textbox', {
      name: 'Draft',
    })
    editor.focus()
    editor.setSelectionRange(7, 7)
    expect(fireEvent.keyDown(editor, { key: 'Enter', isComposing: true })).toBe(
      true
    )
    expect(editor).toHaveValue('"script"')
    await user.keyboard('{Enter}')
    expect(editor).toHaveValue('"script\\n"')
    expect(editor).not.toHaveAttribute('aria-invalid', 'true')
  })
  test('indents by two spaces and leaves invalid JSON editable while loading', async () => {
    const user = userEvent.setup()
    render(<Draft initial='{' />)
    const editor = screen.getByRole<HTMLTextAreaElement>('textbox', {
      name: 'Draft',
    })
    expect(editor).toHaveAttribute('aria-invalid', 'true')
    expect(editor).toHaveClass('overflow-auto', 'whitespace-pre')
    expect(screen.getByRole('button', { name: 'Format JSON' })).toBeDisabled()
    await user.click(editor)
    await user.keyboard('{Tab}')
    expect(editor).toHaveValue('{  ')
    expect(editor.selectionStart).toBe(3)
    expect(editor).toHaveFocus()
  })

  test('pairs brackets during loading and skips the existing closing bracket', async () => {
    const user = userEvent.setup()
    render(<Draft initial='' />)
    const editor = screen.getByRole<HTMLTextAreaElement>('textbox', {
      name: 'Draft',
    })
    await user.click(editor)
    await user.keyboard('{{')
    expect(editor).toHaveValue('{}')
    expect(editor.selectionStart).toBe(1)
    await user.keyboard('}')
    expect(editor).toHaveValue('{}')
    expect(editor.selectionStart).toBe(2)
  })

  test('forwards form attributes and the textarea ref', () => {
    const textareaRef = vi.fn()
    const rendered = render(
      <JsonCodeEditor
        value='{"model":"gpt"}'
        onChange={() => undefined}
        id='json-input'
        name='model_config'
        placeholder='{"model":"gpt"}'
        disabled
        ariaLabel='Model configuration'
        aria-describedby='model-help'
        aria-invalid
        data-form-root='settings-form'
        textareaRef={textareaRef}
      />
    )
    const textarea = screen.getByRole('textbox', {
      name: 'Model configuration',
    })

    expect(textarea).toHaveAttribute('id', 'json-input')
    expect(textarea).toHaveAttribute('name', 'model_config')
    expect(textarea).toHaveAttribute('placeholder', '{"model":"gpt"}')
    expect(textarea).toBeDisabled()
    expect(textarea).toHaveAttribute('aria-describedby', 'model-help')
    expect(textarea).toHaveAttribute('aria-invalid', 'true')
    expect(textarea).toHaveAttribute('data-form-root', 'settings-form')
    expect(textareaRef).toHaveBeenCalledWith(textarea)

    rendered.unmount()
    expect(textareaRef).toHaveBeenLastCalledWith(null)
  })

  test('calls onBlur when focus leaves the editor', () => {
    const onBlur = vi.fn()
    render(
      <JsonCodeEditor
        value='{}'
        onChange={() => undefined}
        onBlur={onBlur}
        ariaLabel='Model configuration'
      />
    )

    fireEvent.blur(screen.getByRole('textbox', { name: 'Model configuration' }))

    expect(onBlur).toHaveBeenCalledOnce()
  })

  test('emits user edits and synchronizes a controlled value', () => {
    const onChange = vi.fn()
    const rendered = render(
      <JsonCodeEditor
        value='{"count":1}'
        onChange={onChange}
        ariaLabel='Model configuration'
      />
    )
    const textarea = screen.getByRole('textbox', {
      name: 'Model configuration',
    })

    fireEvent.input(textarea, { target: { value: '{"count":2}' } })
    expect(onChange).toHaveBeenCalledWith('{"count":2}')

    rendered.rerender(
      <JsonCodeEditor
        value='{"count":3}'
        onChange={onChange}
        ariaLabel='Model configuration'
      />
    )
    expect(textarea).toHaveValue('{"count":3}')
  })

  test('formats valid JSON through the public toolbar action', async () => {
    const user = userEvent.setup()
    const onChange = vi.fn()
    render(<JsonCodeEditor value='{"model":{"ratio":2}}' onChange={onChange} />)

    await user.click(screen.getByRole('button', { name: 'Format JSON' }))

    expect(onChange).toHaveBeenCalledWith(
      '{\n  "model": {\n    "ratio": 2\n  }\n}'
    )
  })
})
