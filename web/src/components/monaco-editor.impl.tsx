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
import * as monaco from 'monaco-editor'
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { useTheme } from '@/context/theme-provider'
import { cn } from '@/lib/utils'

import globalTypes from '../../public/hookjs/types.global.d.ts?raw'
import userTypes from '../../public/hookjs/types.user.d.ts?raw'
import type {
  MonacoEditorHandle,
  MonacoEditorProps,
  HookScope,
} from './monaco-editor'
import EditorWorker from './monaco-editor.worker?worker'
import { lifecycleDeclarations } from './monaco-hook-types'
import JsonWorker from './monaco-json.worker?worker'
import TypeScriptWorker from './monaco-typescript.worker?worker'

import './monaco-editor.css'

self.MonacoEnvironment = {
  getWorker(_id, label) {
    if (label === 'typescript' || label === 'javascript') {
      return new TypeScriptWorker()
    }
    if (label === 'json') return new JsonWorker()
    return new EditorWorker()
  },
}

const defaults = monaco.typescript.typescriptDefaults
defaults.setCompilerOptions({
  allowNonTsExtensions: true,
  noEmit: true,
  strict: true,
  target: monaco.typescript.ScriptTarget.ES2020,
  lib: ['lib.es2020.d.ts'],
  // ModuleDetectionKind.Force isolates identically named functions across rules.
  moduleDetection: 3,
})
defaults.setDiagnosticsOptions({
  noSemanticValidation: false,
  noSyntaxValidation: false,
})

const scopeTypes = { global: globalTypes, user: userTypes }
let nextScript = 0
const libraries = new Map<
  HookScope,
  { users: number; registration: monaco.IDisposable }
>()

function hookDirectory(scope: HookScope): string {
  return `file:///hooks/${scope}/`
}

// A duplicate addExtraLib returns a no-op disposable. The original registration
// must live until the last editor using the declaration closes.
function useDeclaration(scope?: HookScope): void {
  useEffect(() => {
    if (!scope) return
    const uri = `${hookDirectory(scope)}types.${scope}.d.ts`
    const content =
      scope !== 'global' && scope !== 'user'
        ? lifecycleDeclarations(globalTypes, scope.slice('lifecycle-'.length))
        : scopeTypes[scope]
    const library = libraries.get(scope) ?? {
      users: 0,
      registration: defaults.addExtraLib(content, uri),
    }
    libraries.set(scope, library)
    library.users++
    return () => {
      if (--library.users === 0) {
        library.registration.dispose()
        libraries.delete(scope)
      }
    }
  }, [scope])
}

function createEditorHandle(
  editor: monaco.editor.IStandaloneCodeEditor
): MonacoEditorHandle {
  const scrollToLine = (line: number) =>
    editor.revealLineInCenter(Math.max(1, line))
  return {
    focus: () => editor.focus(),
    revealLine(line) {
      scrollToLine(line)
      editor.setPosition({ lineNumber: Math.max(1, line), column: 1 })
    },
    getMarkers() {
      const model = editor.getModel()
      if (!model) return []
      return monaco.editor
        .getModelMarkers({ resource: model.uri })
        .map((marker) => ({
          line: marker.startLineNumber,
          message: marker.message,
        }))
    },
  }
}

function createEditor(host: HTMLElement, props: MonacoEditorProps) {
  const scope = props.hookScope
  const uri = scope
    ? monaco.Uri.parse(`${hookDirectory(scope) + ++nextScript}.ts`)
    : undefined
  const model = monaco.editor.createModel(
    props.value,
    props.language ?? 'javascript',
    uri
  )
  if (props.language === 'json') {
    model.updateOptions({ tabSize: 2, insertSpaces: true })
  }
  const editor = monaco.editor.create(host, {
    model,
    readOnly: props.readOnly,
    automaticLayout: true,
    ariaLabel: props.ariaLabel,
    fontFamily: 'var(--font-mono)',
    fontSize: 12,
    lineHeight: 18,
    minimap: { enabled: false },
    scrollBeyondLastLine: false,
    wordWrap: props.language === 'json' ? 'off' : 'on',
    editContext: props.language === 'json' ? false : undefined,
    placeholder: props.placeholder,
    // The bundled menu styles live in the document, outside Monaco's shadow root.
    useShadowDOM: false,
    fixedOverflowWidgets: true,
    wordBasedSuggestions: props.hookScope ? 'off' : 'currentDocument',
    quickSuggestions: { other: true, comments: false, strings: true },
    suggestOnTriggerCharacters: true,
    tabCompletion: 'on',
    padding: { top: 8, bottom: 8 },
    scrollbar: { verticalScrollbarSize: 8, horizontalScrollbarSize: 8 },
  })
  return { model, editor }
}

export function MonacoEditorImpl(props: MonacoEditorProps) {
  const { t } = useTranslation()
  const { resolvedTheme } = useTheme()
  const host = useRef<HTMLDivElement>(null)
  const editorRef = useRef<monaco.editor.IStandaloneCodeEditor | null>(null)
  const latest = useRef(props)
  latest.current = props
  const scope = props.hookScope
  useDeclaration(scope)

  useEffect(() => {
    if (!host.current) return
    const { editor, model } = createEditor(host.current, latest.current)
    editorRef.current = editor
    const change = editor.onDidChangeModelContent(() => {
      const value = model.getValue()
      if (latest.current.value !== value) latest.current.onChange?.(value)
    })
    const blur = editor.onDidBlurEditorWidget(() => latest.current.onBlur?.())
    const cursor = editor.onDidChangeCursorPosition(({ position }) => {
      latest.current.onCursorChange?.({
        line: position.lineNumber,
        column: position.column,
      })
    })
    const key = editor.onKeyDown((event) => {
      if (
        !latest.current.escapeNewlines ||
        latest.current.readOnly ||
        event.keyCode !== monaco.KeyCode.Enter ||
        event.browserEvent.isComposing ||
        event.shiftKey ||
        event.ctrlKey ||
        event.altKey ||
        event.metaKey
      ) {
        return
      }
      const selection = editor.getSelection()
      if (!selection) return
      const indent =
        model
          .getLineContent(selection.startLineNumber)
          .slice(0, selection.startColumn - 1)
          .match(/^\s*/)?.[0] ?? ''
      event.preventDefault()
      event.stopPropagation()
      editor.executeEdits('escaped-newline', [
        { range: selection, text: `\\n${indent}` },
      ])
    })
    latest.current.onMount?.(createEditorHandle(editor))
    if (latest.current.autoFocus) editor.focus()
    return () => {
      key.dispose()
      blur.dispose()
      cursor.dispose()
      change.dispose()
      editorRef.current = null
      editor.dispose()
      model.dispose()
    }
  }, [scope, props.language])

  useEffect(() => {
    const model = editorRef.current?.getModel()
    if (model && model.getValue() !== props.value) model.setValue(props.value)
  }, [props.value])

  useEffect(() => {
    editorRef.current?.updateOptions({
      readOnly: Boolean(props.readOnly),
      placeholder: props.placeholder,
      ariaLabel: props.ariaLabel ?? t('Code editor'),
    })
  }, [
    props.readOnly,
    props.ariaLabel,
    props.placeholder,
    t,
    scope,
    props.language,
  ])

  useEffect(() => {
    if (props.language !== 'json') return
    // Monaco exposes only ariaLabel through its public options. Associate
    // validation messages with its actual text input as well.
    const input = editorRef.current
      ?.getDomNode()
      ?.querySelector('textarea.inputarea')
    if (!input) return
    if (props.ariaInvalid) {
      input.setAttribute('aria-invalid', String(props.ariaInvalid))
    } else input.removeAttribute('aria-invalid')
    if (props.ariaDescribedBy) {
      input.setAttribute('aria-describedby', props.ariaDescribedBy)
    } else input.removeAttribute('aria-describedby')
  }, [props.ariaInvalid, props.ariaDescribedBy, props.language, scope])

  useEffect(() => {
    if (props.errorLine) editorRef.current?.revealLineInCenter(props.errorLine)
  }, [props.errorLine])

  useEffect(() => {
    monaco.editor.setTheme(resolvedTheme === 'dark' ? 'vs-dark' : 'vs')
  }, [resolvedTheme, scope, props.language])

  return (
    <div
      ref={host}
      data-editor-theme={resolvedTheme}
      className={cn(
        'border-input bg-background min-w-0 shrink-0 rounded-lg border',
        !props.readOnly && 'monaco-editor-input',
        props.className
      )}
      style={{
        minHeight: props.minHeight ?? '9rem',
        height: props.height ?? props.minHeight,
      }}
    />
  )
}
