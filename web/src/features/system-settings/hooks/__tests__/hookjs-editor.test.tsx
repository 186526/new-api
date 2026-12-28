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
import { act, cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useForm } from 'react-hook-form'
import { afterEach, expect, it, vi } from 'vitest'

import { Form } from '@/components/ui/form'
import { api } from '@/lib/api'

import { HookJSEditor } from '../hookjs-editor'
import { parseHookSetting } from '../hookjs-setting'
import { appendSnippet, hookTemplates } from '../hookjs-templates'

afterEach(() => {
  vi.restoreAllMocks()
  cleanup()
})

type FormValues = { hookjs: string }

function renderEditor(hookjs: string) {
  const current = { value: hookjs }

  function Harness() {
    const form = useForm<FormValues>({ defaultValues: { hookjs } })
    current.value = form.watch('hookjs')
    return (
      <Form {...form}>
        <HookJSEditor<FormValues>
          control={form.control}
          name='hookjs'
          label='Hook scripts'
          description='Rules'
        />
      </Form>
    )
  }

  render(<Harness />)
  return {
    value: () => current.value,
  }
}

it('reports a broken document before a save', () => {
  const parsed = parseHookSetting('{"fields": [')

  expect(parsed.valid).toBe(false)
  expect(parsed.scriptErrors).toHaveLength(1)
})

it('accepts an empty setting and one script per rule', () => {
  expect(parseHookSetting('')).toEqual({
    scriptErrors: [],
    fields: [],
    valid: true,
  })
  expect(
    parseHookSetting(
      JSON.stringify({
        fields: [
          { key: 'chat', path: '', mode: 'exact', script: 'function hook(){}' },
        ],
        size: 1,
      })
    ).valid
  ).toBe(true)
})

it('names the rule whose script is missing', () => {
  const parsed = parseHookSetting(
    JSON.stringify({
      fields: [{ key: 'chat', path: '', mode: 'exact', script: 1 }],
    })
  )

  expect(parsed.valid).toBe(false)
  expect(parsed.scriptErrors).toEqual(['Field 1 has no script'])
})

it('inserts the redaction template into the rule the field is editing', async () => {
  const user = userEvent.setup()
  const original =
    "function requestHook(input) {\n  return { action: 'pass' }\n}"
  const redact = hookTemplates.find((template) => template.name === 'redaction')
  renderEditor(
    JSON.stringify({
      fields: [{ key: 'chat', path: '', mode: 'exact', script: original }],
      size: 1,
    })
  )

  const mount = screen.getByTestId('hook-script-editor')
  const panel = mount.closest<HTMLElement>('[aria-label="chat"]')
  const textarea = document.querySelector<HTMLTextAreaElement>(
    '.json-code-editor-textarea'
  )
  if (!redact || !panel || !textarea) {
    throw new Error(
      'the rule panel, its JSON editor or the template is missing'
    )
  }
  await act(async () => {
    await user.click(within(panel).getByRole('button', { name: 'redaction' }))
  })

  // The JSON editor holds the escaped script, so the escaped template is what
  // the field value must now end with.
  const expected = appendSnippet(original, redact.render())
  expect(textarea.value).toContain(JSON.stringify(expected).slice(1, -1))
  expect(parseHookSetting(textarea.value).valid).toBe(true)
  expect(() => new Function(expected)).not.toThrow()
  expect(expected).toContain('redaction.on()')
})

it('adds a rule to an empty setting and edits its names', async () => {
  const user = userEvent.setup()
  const editor = renderEditor('{"fields": []}')

  await user.click(screen.getByRole('button', { name: 'Add rule' }))
  expect(parseHookSetting(editor.value()).fields).toHaveLength(1)

  await user.type(
    screen.getByRole('textbox', { name: 'Group or model' }),
    'gpt-4o-mini'
  )
  expect(parseHookSetting(editor.value()).fields[0]).toMatchObject({
    key: 'gpt-4o-mini',
  })

  await user.type(
    screen.getByRole('textbox', { name: 'Path' }),
    '/v1/chat/completions'
  )
  expect(parseHookSetting(editor.value()).fields[0]).toMatchObject({
    path: '/v1/chat/completions',
  })
})

it('deletes a rule and keeps the others', async () => {
  const user = userEvent.setup()
  const editor = renderEditor(
    JSON.stringify({
      fields: [
        { key: 'first', path: '', mode: 'exact', script: 'function hook(){}' },
        { key: 'second', path: '', mode: 'exact', script: 'function hook(){}' },
      ],
      size: 2,
    })
  )

  await user.click(screen.getAllByRole('button', { name: 'Delete rule' })[0])
  const remaining = parseHookSetting(editor.value()).fields
  expect(remaining).toHaveLength(1)
  expect(remaining[0]).toMatchObject({ key: 'second' })
  expect(editor.value()).not.toContain('"first"')
  expect(JSON.parse(editor.value()).size).toBe(1)

  // The panel left behind must show the rule that is still there, or the
  // next keystroke would write the deleted rule's name onto it.
  const input = screen.getByRole('textbox', { name: 'Group or model' })
  expect((input as HTMLInputElement).value).toBe('second')
  await user.type(input, '-2')
  expect(parseHookSetting(editor.value()).fields[0]).toMatchObject({
    key: 'second-2',
  })
})

it('adds a rule to an empty setting left as a blank editor', async () => {
  const user = userEvent.setup()
  const editor = renderEditor('')

  await user.click(screen.getByRole('button', { name: 'Add rule' }))
  expect(parseHookSetting(editor.value()).fields).toHaveLength(1)
})

it('adds no rule while the setting is not valid JSON', async () => {
  renderEditor('{"fields": [')

  expect(
    screen.getByRole('button', { name: 'Add rule' }).hasAttribute('disabled')
  ).toBe(true)
})

it('checks independent rules in bounded groups and keeps failures beside their scripts', async () => {
  const user = userEvent.setup()
  const fields = Array.from({ length: 5 }, (_, index) => ({
    key: `rule-${index}`,
    path: '',
    mode: 'exact',
    script: 'function requestHook(){}',
  }))
  let release!: () => void
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  const request = vi
    .spyOn(api, 'post')
    .mockImplementation(async (_url, data) => {
      await gate
      const key = (data as { key: string }).key
      if (key === 'rule-1') throw new Error('offline')
      const result =
        key === 'rule-2'
          ? { status: 'invalid', message: 'syntax error' }
          : { status: 'ok' }
      return { data: { success: true, data: result } }
    })
  renderEditor(JSON.stringify({ fields, size: fields.length }))
  await user.click(screen.getByRole('button', { name: 'Check scripts' }))
  expect(request).toHaveBeenCalledTimes(4)
  expect(screen.getAllByText('Checking…')).toHaveLength(5)
  release()
  expect(await screen.findByText(/syntax error/)).toBeVisible()
  expect(screen.getAllByText('Passed')).toHaveLength(3)
  expect(screen.getAllByRole('alert')).toHaveLength(2)
  await user.type(
    screen.getAllByRole('textbox', { name: 'Group or model' })[0],
    'x'
  )
  expect(screen.queryByText('Passed')).not.toBeInTheDocument()
  expect(screen.getByText('Unsaved changes')).toBeVisible()
})

it('cancels a pending check when a rule changes and ignores late results', async () => {
  const user = userEvent.setup()
  let release!: () => void
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  const request = vi.spyOn(api, 'post').mockImplementation(async () => {
    await gate
    return {
      data: {
        success: true,
        data: { status: 'invalid', message: 'old error' },
      },
    }
  })
  renderEditor(
    JSON.stringify({
      fields: [
        {
          key: 'chat',
          mode: 'exact',
          path: '',
          script: 'function requestHook(){}',
        },
      ],
    })
  )
  await user.click(screen.getByRole('button', { name: 'Check scripts' }))
  const signal = request.mock.calls[0][2]?.signal
  expect(signal?.aborted).toBe(false)
  await user.type(screen.getByRole('textbox', { name: 'Group or model' }), 'x')
  expect(signal?.aborted).toBe(true)
  await act(async () => {
    release()
    await gate
  })
  expect(screen.queryByText(/old error/)).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Check scripts' })).toBeEnabled()
})
