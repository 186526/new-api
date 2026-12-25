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
import {
  autocompletion,
  closeBrackets,
  closeBracketsKeymap,
  completionKeymap,
} from '@codemirror/autocomplete'
import { javascript } from '@codemirror/lang-javascript'
import { EditorState } from '@codemirror/state'
import {
  EditorView,
  highlightActiveLine,
  keymap,
  lineNumbers,
  type ViewUpdate,
} from '@codemirror/view'
import { useEffect, useRef } from 'react'

import { Button } from '@/components/ui/button'

import {
  appendSnippet,
  hookCompletionSource,
  hookTemplates,
} from './hookjs-templates'

export type HookScriptEditorProps = {
  label: string
  placeholder?: string
  value: string
  onChange: (value: string) => void
  onBlur?: () => void
  ariaLabel: string
}

const editorTheme = EditorView.theme({
  '&': {
    minHeight: '9rem',
    maxHeight: '20rem',
    fontSize: '0.75rem',
    backgroundColor: 'transparent',
  },
  '.cm-scroller': {
    overflow: 'auto',
    fontFamily: 'var(--font-mono)',
    lineHeight: '1.5',
  },
  '.cm-gutters': {
    backgroundColor: 'transparent',
    color: 'var(--muted-foreground)',
    border: 'none',
  },
  '&.cm-focused': { outline: 'none' },
})

function insertTemplate(view: EditorView, snippet: string) {
  const insert = appendSnippet(view.state.doc.toString(), snippet)
  view.dispatch({
    changes: { from: view.state.doc.length, insert },
    selection: { anchor: 0 },
    scrollIntoView: true,
  })
  view.focus()
}

/**
 * One rule's script. The base editor only understands JSON, so a script gets
 * a JavaScript editor of its own with the Hook contract offered as
 * completions and ready-made templates beside it.
 */
export function HookScriptEditor(props: HookScriptEditorProps) {
  const mountRef = useRef<HTMLDivElement>(null)
  const viewRef = useRef<EditorView | null>(null)
  const latestRef = useRef(props)
  latestRef.current = props

  useEffect(() => {
    const mount = mountRef.current
    if (!mount) {
      return
    }
    const handleEditorUpdate = (update: ViewUpdate) => {
      if (update.docChanged) {
        latestRef.current.onChange(update.state.doc.toString())
      }
    }
    const view = new EditorView({
      parent: mount,
      state: EditorState.create({
        doc: latestRef.current.value,
        extensions: [
          lineNumbers(),
          highlightActiveLine(),
          closeBrackets(),
          javascript(),
          autocompletion({ override: [hookCompletionSource] }),
          keymap.of([...closeBracketsKeymap, ...completionKeymap]),
          EditorView.lineWrapping,
          editorTheme,
          EditorView.contentAttributes.of({
            'aria-label': latestRef.current.ariaLabel,
            spellcheck: 'false',
          }),
          // The listener is created once but reads the callbacks through
          // latestRef, so it reports the current rule rather than its first
          // render's onChange.
          EditorView.updateListener.of(handleEditorUpdate),
          EditorView.domEventHandlers({
            blur: () => latestRef.current.onBlur?.(),
          }),
        ],
      }),
    })
    viewRef.current = view
    return () => {
      view.destroy()
      viewRef.current = null
    }
  }, [])

  useEffect(() => {
    const view = viewRef.current
    if (!view || view.state.doc.toString() === props.value) {
      return
    }
    view.dispatch({
      changes: { from: 0, to: view.state.doc.length, insert: props.value },
    })
  }, [props.value])

  const insertSnippet = (snippet: string) => {
    const view = viewRef.current
    if (view) {
      insertTemplate(view, snippet)
      return
    }
    latestRef.current.onChange(appendSnippet(props.value, snippet))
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
      <div
        ref={mountRef}
        className='text-foreground px-2 py-1 font-mono text-xs'
        data-testid='hook-script-editor'
      />
      {props.placeholder && !props.value ? (
        <p className='text-muted-foreground px-2 pb-1 text-xs'>
          {props.placeholder}
        </p>
      ) : null}
    </div>
  )
}
