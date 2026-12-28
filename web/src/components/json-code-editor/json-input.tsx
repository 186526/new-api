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
import { useEffect, useRef, useState } from 'react'

import type { JsonCodeEditorProps } from '@/components/json-code-editor'
import {
  MonacoEditor,
  type MonacoEditorHandle,
} from '@/components/monaco-editor'
import { Textarea } from '@/components/ui/textarea'
import { cn } from '@/lib/utils'

import {
  editDuringLoad,
  createScrollLayerSynchronizer,
  getCursorLocation,
  type CursorLocation,
} from './json-code-editor-utils'

type Props = JsonCodeEditorProps & {
  onCursorChange: (position: CursorLocation) => void
}

export function JsonInput(props: Props) {
  const input = useRef<HTMLTextAreaElement>(null)
  const lines = useRef<HTMLPreElement>(null)
  const editor = useRef<MonacoEditorHandle>(null)
  const [ready, setReady] = useState(false)
  const textareaRef = props.textareaRef
  useEffect(() => {
    textareaRef?.(input.current)
    return () => textareaRef?.(null)
  }, [textareaRef])
  useEffect(() => {
    if (ready || !lines.current || !input.current) return
    const textarea = input.current
    const scroll = createScrollLayerSynchronizer(textarea, {
      lineNumberLayer: lines.current,
    })
    textarea.addEventListener('scroll', scroll.sync)
    return () => {
      textarea.removeEventListener('scroll', scroll.sync)
      scroll.cancel()
    }
  }, [ready])

  function updateCursor(): void {
    const element = input.current
    if (!ready && element) {
      props.onCursorChange(
        getCursorLocation(element.value, element.selectionStart)
      )
    }
  }
  function onMount(handle: MonacoEditorHandle): void {
    editor.current = handle
    // Do not replace an active selection or an in-progress IME composition.
    if (document.activeElement !== input.current) setReady(true)
  }

  // Monaco's IME buffer only holds part of a document. Keep the native form
  // field and its ref stable through loading, validation and FormData reads.
  return (
    <>
      {!ready && (
        <pre
          ref={lines}
          aria-hidden='true'
          className='text-muted-foreground pointer-events-none absolute top-2 left-0 w-10 text-right font-mono text-xs leading-5'
        >
          {props.value
            .split('\n')
            .map((_, index) => index + 1)
            .join('\n')}
        </pre>
      )}
      <Textarea
        ref={input}
        id={props.id}
        name={props.name}
        className={cn(
          'json-code-editor-textarea',
          ready
            ? 'sr-only min-h-0 p-0'
            : 'ml-10 h-full max-h-none w-[calc(100%-2.5rem)] resize-none overflow-auto rounded-none border-0 pl-1 font-mono text-xs leading-5 whitespace-pre md:text-xs'
        )}
        value={props.value}
        disabled={props.disabled}
        placeholder={props.placeholder}
        aria-label={props.ariaLabel}
        aria-hidden={ready || undefined}
        tabIndex={ready ? -1 : undefined}
        aria-describedby={props['aria-describedby']}
        aria-invalid={props['aria-invalid']}
        data-form-root={props['data-form-root']}
        spellCheck={false}
        onChange={(event) => {
          props.onChange(event.target.value)
          updateCursor()
        }}
        onSelect={updateCursor}
        onKeyDown={(event) => editDuringLoad(event, props)}
        onFocus={() => {
          if (ready) editor.current?.focus()
        }}
        onBlur={() => {
          if (!ready) {
            if (editor.current) setReady(true)
            props.onBlur?.()
          }
        }}
      />
      <div
        className={cn('absolute inset-0', !ready && 'invisible')}
        inert={Boolean(props.disabled) || !ready}
      >
        <MonacoEditor
          language='json'
          value={props.value}
          onChange={props.onChange}
          onMount={onMount}
          readOnly={props.disabled}
          ariaLabel={props.ariaLabel}
          ariaInvalid={props['aria-invalid']}
          ariaDescribedBy={props['aria-describedby']}
          placeholder={props.placeholder}
          className='rounded-none border-0'
          height='100%'
          minHeight='0'
          onBlur={props.onBlur}
          onCursorChange={ready ? props.onCursorChange : undefined}
          escapeNewlines={props.allowMultiple}
          fallback={null}
        />
      </div>
    </>
  )
}
