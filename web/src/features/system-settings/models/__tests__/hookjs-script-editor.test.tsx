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
import { CompletionContext } from '@codemirror/autocomplete'
import { EditorState } from '@codemirror/state'
import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import { HookScriptEditor } from '../hookjs-script-editor'
import { hookCompletionSource, hookTemplates } from '../hookjs-templates'

afterEach(() => {
  cleanup()
})

function ScriptEditorHarness(props: {
  initial: string
  onChange?: (value: string) => void
}) {
  const [value, setValue] = useState(props.initial)
  return (
    <HookScriptEditor
      label='chat'
      value={value}
      onChange={(next) => {
        setValue(next)
        props.onChange?.(next)
      }}
      ariaLabel='chat'
    />
  )
}

function templateNamed(name: string) {
  const template = hookTemplates.find((entry) => entry.name === name)
  if (!template) {
    throw new Error(`no ${name} template`)
  }
  return template
}

it('ships templates the gateway accepts as a complete function each', () => {
  const definitions = new Map(
    hookTemplates.map((template) => [
      template.name,
      new Function(template.render()),
    ])
  )

  expect([...definitions.keys()]).toEqual([
    'requestHook',
    'responseHook',
    'redactHook',
    'observe-annotate',
  ])

  const redactInput = {
    kind: 'redact' as const,
    items: [{ id: '1', scope: 'body', path: 'message', text: 'sk-live' }],
  }
  const defined = (name: string) =>
    new Function(`return (${templateNamed(name).render()})`)()
  expect(defined('redactHook')(redactInput)).toEqual({ matches: [] })
  expect(
    new Function(`return (${templateNamed('observe-annotate').render()})`)()({
      observe: { finish_reason: 'stop', status: 200 },
    })
  ).toMatchObject({ action: 'annotate', tags: { status: '200' } })
  // A non-streamed response carries no observe terminal, so the template must
  // pass instead of reading members off an undefined input.observe.
  expect(
    new Function(`return (${templateNamed('observe-annotate').render()})`)()({})
  ).toEqual({ action: 'pass' })
  expect(typeof new Function(templateNamed('requestHook').render())).toBe(
    'function'
  )
  expect(typeof new Function(templateNamed('responseHook').render())).toBe(
    'function'
  )
})

it('offers the Hook contract beside JavaScript code only', () => {
  const code =
    'function redactHook(input) {\\n  return { matches: [] }\\n}\\nredact'
  const codeState = EditorState.create({ doc: code })
  const options = hookCompletionSource(
    new CompletionContext(codeState, codeState.doc.length, true)
  )
  const labels = options?.options.map((option) => option.label) ?? []

  expect(labels).toEqual(
    expect.arrayContaining([
      '__hookInput',
      'requestHook',
      'responseHook',
      'hook',
      'redactHook',
      'pass',
      'rewrite',
      'reject',
      'annotate',
      'body',
      'model',
      'headers',
      'status',
      'message',
      'note',
      'matches',
    ])
  )

  const stringSource = "function hook() {\\n  return { message: 'redact' }\\n}"
  const stringState = EditorState.create({ doc: stringSource })
  const stringPosition = stringSource.lastIndexOf('redact')
  expect(
    hookCompletionSource(
      new CompletionContext(stringState, stringPosition, true)
    )
  ).toBeNull()
})

it('inserts a chosen template through the editor change callback', async () => {
  const user = userEvent.setup()
  const changes: string[] = []
  render(
    <ScriptEditorHarness initial='' onChange={(value) => changes.push(value)} />
  )

  await user.click(screen.getByRole('button', { name: 'redactHook' }))

  expect(changes.at(-1)).toBe(templateNamed('redactHook').render())
  expect(screen.getByRole('group', { name: 'chat' })).toBeTruthy()
})

it('appends a template to a script the rule already holds', async () => {
  const user = userEvent.setup()
  const changes: string[] = []
  render(
    <ScriptEditorHarness
      initial='function requestHook() {}'
      onChange={(value) => changes.push(value)}
    />
  )

  await user.click(screen.getByRole('button', { name: 'observe-annotate' }))

  const next = changes.at(-1) ?? ''
  expect(next.startsWith('function requestHook() {}')).toBe(true)
  expect(next).toContain("action: 'annotate'")
  // Two complete functions in one file: check them without running them.
  expect(() => new Function(`${next}\nreturn 1`)).not.toThrow()
})

it('reports focus moving out of the script', async () => {
  const user = userEvent.setup()
  const onBlur = vi.fn()
  render(
    <HookScriptEditor
      label='chat'
      value='function hook() {}'
      onChange={() => {}}
      onBlur={onBlur}
      ariaLabel='chat'
    />
  )

  const editor = screen.getByTestId('hook-script-editor')
  await user.click(within(editor).getByRole('textbox'))
  await user.click(document.body)

  expect(onBlur).toHaveBeenCalled()
})
