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
import { useRef } from 'react'

import { HookCodeEditor } from '@/components/hook-code-editor'
import type { MonacoEditorHandle } from '@/components/monaco-editor'
import { Button } from '@/components/ui/button'

import { appendSnippet, hookTemplates } from './hookjs-templates'

export type HookScriptEditorProps = {
  label: string
  placeholder?: string
  value: string
  onChange: (value: string) => void
  ariaLabel: string
  /** Line a failed check reported; the editor scrolls to it once it mounts. */
  errorLine?: number
}

/**
 * One rule's script. The editor loads Monaco only when the Hook setting is
 * opened and completes against the declaration the gateway serves.
 */
export function HookScriptEditor(props: HookScriptEditorProps) {
  const editorRef = useRef<MonacoEditorHandle | null>(null)

  const insertSnippet = (snippet: string) => {
    props.onChange(appendSnippet(props.value, snippet))
    editorRef.current?.focus()
  }

  return (
    <div
      role='group'
      aria-label={props.ariaLabel}
      className='border-input bg-background focus-within:border-ring focus-within:ring-ring/50 overflow-hidden rounded-lg border transition-colors focus-within:ring-3'
    >
      <div className='bg-muted/30 flex flex-wrap items-center gap-1 border-b px-2 py-1'>
        <span className='text-muted-foreground mr-1 truncate text-xs'>
          {props.label}
        </span>
        <span className='text-muted-foreground/60 text-xs' aria-hidden='true'>
          |
        </span>
        {hookTemplates.map((template) => (
          <Button
            key={template.name}
            type='button'
            variant='ghost'
            size='sm'
            className='h-6 px-2 font-mono text-xs'
            onClick={() => insertSnippet(template.render())}
          >
            {template.name}
          </Button>
        ))}
      </div>
      <div data-testid='hook-script-editor'>
        <HookCodeEditor
          value={props.value}

          hookScope='global'
          errorLine={props.errorLine}
          onChange={props.onChange}
          onMount={(handle) => {
            editorRef.current = handle
          }}
          className='text-foreground rounded-none border-0 font-mono text-xs focus-within:outline-hidden'
          minHeight='9rem'
          height='18rem'
          ariaLabel={props.ariaLabel}
        />
      </div>
      {props.placeholder && !props.value ? (
        <p className='text-muted-foreground px-2 pb-1 text-xs'>
          {props.placeholder}
        </p>
      ) : null}
    </div>
  )
}
