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
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import { MonacoEditor } from '../monaco-editor'

afterEach(() => {
  cleanup()
})

function HiddenEditorHarness() {
  const [visible, setVisible] = useState(true)
  return (
    <>
      {visible ? (
        <MonacoEditor value='const hidden = true' ariaLabel='Hidden editor' />
      ) : null}
      <button type='button' onClick={() => setVisible(false)}>
        Remove editor
      </button>
    </>
  )
}

function EditableHarness(props: { onChange: (value: string) => void }) {
  const [value, setValue] = useState('function hook() {}')
  return (
    <MonacoEditor
      value={value}
      ariaLabel='Hook script'
      minHeight='12rem'
      className='h-40'
      onChange={(next) => {
        setValue(next)
        props.onChange(next)
      }}
    />
  )
}

it('renders the controlled value in an accessible editor', () => {
  render(
    <MonacoEditor
      value='const answer = 42'
      ariaLabel='Hook script'
      className='h-40'
    />
  )

  expect(screen.getByRole('textbox', { name: 'Hook script' })).toHaveValue(
    'const answer = 42'
  )
  expect(screen.getByTestId('monaco-editor-facade')).toHaveClass('h-40')
})

it('calls onChange when the user types', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  render(<EditableHarness onChange={onChange} />)
  const editor = screen.getByRole('textbox', { name: 'Hook script' })

  await user.click(editor)
  await user.keyboard('\n')

  expect(onChange).toHaveBeenLastCalledWith('function hook() {}\n')
  expect(editor).toHaveValue('function hook() {}\n')
})

it('keeps the same editable field and consumes Escape before the surrounding form', async () => {
  const user = userEvent.setup()
  const onEscape = vi.fn()
  render(
    <div
      onKeyDown={(event) => {
        if (event.key === 'Escape') onEscape()
      }}
    >
      <EditableHarness onChange={vi.fn()} />
    </div>
  )
  const input = screen.getByRole('textbox')
  const expand = screen.getByRole('button', { name: 'Full screen' })
  expect(expand).toHaveAttribute('type', 'button')
  await user.click(expand)
  expect(screen.getByRole('button', { name: 'Exit full screen' })).toBeVisible()
  await user.type(input, ' // changed')
  await user.keyboard('{Escape}')
  expect(onEscape).not.toHaveBeenCalled()
  expect(screen.getByRole('textbox')).toBe(input)
  expect(input).toHaveValue('function hook() {} // changed')
  expect(screen.getByRole('button', { name: 'Full screen' })).toBeVisible()
  await user.keyboard('{Escape}')
  expect(onEscape).toHaveBeenCalledOnce()
})

it('keeps a read-only editor unchanged when the user types', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  render(
    <MonacoEditor
      value='const source = true'
      readOnly
      ariaLabel='Plugin source'
      onChange={onChange}
    />
  )
  const editor = screen.getByRole('textbox', { name: 'Plugin source' })

  await user.click(editor)
  await user.keyboard('changed')

  expect(onChange).not.toHaveBeenCalled()
  expect(editor).toHaveValue('const source = true')
})

it('cycles keyboard focus inside the expanded editor until Escape', async () => {
  const user = userEvent.setup()
  render(
    <>
      <input aria-label='Before' />
      <EditableHarness onChange={vi.fn()} />
      <input aria-label='After' />
    </>
  )
  await user.click(screen.getByRole('button', { name: 'Full screen' }))
  const exit = screen.getByRole('button', { name: 'Exit full screen' })
  const script = screen.getByRole('textbox', { name: 'Hook script' })
  exit.focus()
  await user.tab({ shift: true })
  expect(script).toHaveFocus()
  await user.tab()
  expect(exit).toHaveFocus()
  await user.keyboard('{Escape}')
  expect(script).toHaveFocus()
  await user.tab()
  expect(screen.getByLabelText('After')).toHaveFocus()
})

it('ignores a synthetic change event when the editor is read-only', () => {
  const onChange = vi.fn()
  render(
    <MonacoEditor
      value='const source = true'
      readOnly
      ariaLabel='Plugin source'
      onChange={onChange}
    />
  )

  fireEvent.change(screen.getByRole('textbox', { name: 'Plugin source' }), {
    target: { value: 'changed' },
  })

  expect(onChange).not.toHaveBeenCalled()
})

it('provides a mount handle with marker lookup in tests', () => {
  const onMount = vi.fn()
  render(
    <MonacoEditor
      value='const value = 1'
      ariaLabel='Hook script'
      onMount={onMount}
    />
  )

  const handle = onMount.mock.calls[0]?.[0]
  expect(handle).toBeDefined()
  expect(() => handle.focus()).not.toThrow()
  expect(() => handle.revealLine(3)).not.toThrow()
  expect(handle.getMarkers()).toEqual([])
})

it('preserves the configured height for a read-only script', () => {
  const onMount = vi.fn()
  render(
    <MonacoEditor
      value='const value = 1'
      readOnly
      ariaLabel='Plugin source'
      height='14rem'
      onMount={onMount}
    />
  )

  const handle = onMount.mock.calls[0]?.[0]
  expect(() => handle.revealLine(2)).not.toThrow()
  expect(screen.getByTestId('monaco-editor-facade')).toHaveStyle({
    height: '14rem',
  })
})

it('removes the editor when its parent unmounts it', async () => {
  const user = userEvent.setup()
  render(<HiddenEditorHarness />)

  await user.click(screen.getByRole('button', { name: 'Remove editor' }))

  expect(
    screen.queryByRole('textbox', { name: 'Hidden editor' })
  ).not.toBeInTheDocument()
})
