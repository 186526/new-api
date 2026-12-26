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
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, expect, it } from 'vitest'

import { HookScriptEditor } from '../hookjs-script-editor'
import { hookTemplates } from '../hookjs-templates'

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

it('registers typed rules and handles a terminal event', () => {
  const rules = new Map<string, (it: unknown) => unknown>()
  for (const template of hookTemplates) {
    const chain = {
      where: () => chain,
      addHook: (fn: (it: unknown) => unknown) => rules.set(template.name, fn),
    }
    const event = { on: () => chain }
    new Function(
      'request',
      'response',
      'redaction',
      'stream',
      template.render()
    )(event, event, event, event)
  }
  expect([...rules.keys()]).toEqual([
    'request',
    'session.usage',
    'response',
    'redaction',
    'stream',
  ])
  expect(rules.get('redaction')?.({ items: [] })).toEqual({ matches: [] })
  expect(rules.get('stream')?.({ finish_reason: 'done' })).toEqual({
    action: 'annotate',
    note: 'done',
  })
  const draft = { model: 'large' }
  rules.get('session.usage')?.(draft)
  expect(draft.model).toBe('deepseek-v4.1-flash')
})

it('inserts a chosen template through the editor change callback', async () => {
  const user = userEvent.setup()
  const changes: string[] = []
  render(
    <ScriptEditorHarness initial='' onChange={(value) => changes.push(value)} />
  )

  await user.click(screen.getByRole('button', { name: 'redaction' }))

  expect(changes.at(-1)).toBe(templateNamed('redaction').render())
  expect(screen.getByRole('group', { name: 'chat' })).toBeTruthy()
})

it('appends a template to a script the rule already holds', async () => {
  const user = userEvent.setup()
  const changes: string[] = []
  render(
    <ScriptEditorHarness
      initial='request.on().addHook(() => {})'
      onChange={(value) => changes.push(value)}
    />
  )

  await user.click(screen.getByRole('button', { name: 'stream' }))

  const next = changes.at(-1) ?? ''
  expect(next.startsWith('request.on().addHook(() => {})')).toBe(true)
  expect(next).toContain("action: 'annotate'")
  // Two registration statements in one file: check them without running them.
  expect(() => new Function(`${next}\nreturn 1`)).not.toThrow()
})
