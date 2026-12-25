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
import * as monaco from 'monacoEditorApi'
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { useTheme } from '@/context/theme-provider'
import { cn } from '@/lib/utils'

import type {
  MonacoEditorHandle,
  MonacoEditorLanguage,
  MonacoEditorProps,
} from './monaco-editor'

import './monaco-editor.css'
import editorWorker from './monaco-editor.worker?worker'
import typescriptWorker from './monaco-typescript.worker?worker'

export type MonacoEditorImplProps = MonacoEditorProps & {
  onLoadError?: () => void
}

type ScriptTargetValue = number
type ScriptServiceDefaults = {
  setCompilerOptions: (options: {
    allowNonTsExtensions: boolean
    checkJs: boolean
    allowJs: boolean
    noEmit: boolean
    target: ScriptTargetValue
    lib: string[]
    strict: boolean
  }) => void
  setDiagnosticsOptions: (options: {
    noSemanticValidation: boolean
    noSyntaxValidation: boolean
  }) => void
  addExtraLib: (content: string, path: string) => monaco.IDisposable
}

const languageIds: Record<MonacoEditorLanguage, MonacoEditorLanguage> = {
  javascript: 'javascript',
  json: 'json',
  typescript: 'typescript',
}

const compilerOptions: Parameters<
  ScriptServiceDefaults['setCompilerOptions']
>[0] = {
  allowNonTsExtensions: true,
  checkJs: true,
  allowJs: true,
  noEmit: true,
  target: 7,
  lib: ['es2020'],
  strict: true,
}

type CodeSurfaces = Pick<
  MonacoEditorProps,
  'value' | 'language' | 'readOnly' | 'onChange' | 'onMount' | 'ariaLabel'
> & {
  autoFocus: boolean
}

const ariaLabelKeys: Record<string, string> = {
  other: 'Code editor',
  user: 'Script',
}

function translateAriaLabel(
  label: string | undefined,
  t: (key: string) => string
): string {
  if (!label) {
    return t('Code editor')
  }
  const hookKey = label.match(/^hook-(user|other):(.+)$/)
  if (hookKey) {
    return `${t(ariaLabelKeys[hookKey[1]])}: ${hookKey[2]}`
  }
  return t(label)
}

const monacoCodeFont = 'var(--font-mono)'

function applyTheme(resolvedTheme: 'light' | 'dark'): void {
  if (!monaco.editor.getEditors().length) {
    return
  }
  monaco.editor.setTheme(resolvedTheme === 'dark' ? 'vs-dark' : 'vs')
}

function configureWorkers(): void {
  self.MonacoEnvironment = {
    getWorker(_workerId: string, label: string): Worker {
      if (label === 'typescript' || label === 'javascript') {
        return new typescriptWorker()
      }
      return new editorWorker()
    },
  }
}

function configureTypeScript(defaultsList: ScriptServiceDefaults[]): void {
  for (const defaults of defaultsList) {
    defaults.setCompilerOptions(compilerOptions)
    defaults.setDiagnosticsOptions({
      noSemanticValidation: false,
      noSyntaxValidation: false,
    })
  }
}

async function configureTypeScriptLanguage(): Promise<ScriptServiceDefaults[]> {
  const { javascriptDefaults, typescriptDefaults } =
    await import('monacoTypeScriptLanguage')
  const languageDefaults = [typescriptDefaults, javascriptDefaults]
  configureTypeScript(languageDefaults)
  return languageDefaults
}

function registerTypesLib(
  typesLib: NonNullable<MonacoEditorProps['typesLib']>,
  defaults: ScriptServiceDefaults[]
) {
  const uri = typesLib.path.startsWith('file://')
    ? typesLib.path
    : `file:///${typesLib.path.replace(/^\/+/, '')}`
  const libs = defaults.map((serviceDefaults) =>
    serviceDefaults.addExtraLib(typesLib.content, uri)
  )
  return () => {
    for (const lib of libs) {
      lib.dispose()
    }
  }
}

function applyEditorValue(
  editor: monaco.editor.IStandaloneCodeEditor,
  value: string
): void {
  const model = editor.getModel()
  if (model && model.getValue() !== value) {
    model.setValue(value)
  }
}

function markerLine(marker: monaco.editor.IMarker): number {
  return marker.startLineNumber
}

function createEditorHandle(
  editor: monaco.editor.IStandaloneCodeEditor
): MonacoEditorHandle {
  return {
    focus: () => editor.focus(),
    revealLine: (line: number) => {
      const target = Math.max(1, line)
      editor.revealLineInCenter(target)
      editor.setPosition({ lineNumber: target, column: 1 })
    },
    getMarkers: () => {
      const model = editor.getModel()
      if (!model) {
        return []
      }
      return monaco.editor
        .getModelMarkers({ resource: model.uri })
        .map((marker: monaco.editor.IMarker) => ({
          line: markerLine(marker),
          message: marker.message,
        }))
    },
  }
}

function createEditor(surface: HTMLElement, props: CodeSurfaces) {
  const model = monaco.editor.createModel(
    props.value,
    languageIds[props.language ?? 'javascript']
  )
  const editor = monaco.editor.create(surface, {
    model,
    readOnly: props.readOnly ?? false,
    automaticLayout: true,
    ariaLabel: props.ariaLabel,
    fontFamily: monacoCodeFont,
    fontSize: 12,
    lineHeight: 18,
    minimap: { enabled: false },
    scrollBeyondLastLine: false,
    wordWrap: 'on',
    padding: { top: 8, bottom: 8 },
    scrollbar: { verticalScrollbarSize: 8, horizontalScrollbarSize: 8 },
  })
  const editListener = editor.onDidChangeModelContent(() => {
    props.onChange?.(model.getValue())
  })
  props.onMount?.(createEditorHandle(editor))
  if (props.autoFocus) {
    editor.focus()
  }
  return {
    editor,
    dispose: () => {
      editListener.dispose()
      editor.dispose()
      model.dispose()
    },
  }
}

export function MonacoEditorImpl(props: MonacoEditorImplProps) {
  const { t } = useTranslation()
  const { resolvedTheme } = useTheme()
  const hostRef = useRef<HTMLDivElement>(null)
  const editorRef = useRef<monaco.editor.IStandaloneCodeEditor | null>(null)
  const typescriptDefaultsRef = useRef<ScriptServiceDefaults[] | null>(null)
  const latestPropsRef = useRef(props)
  latestPropsRef.current = props

  useEffect(() => {
    configureWorkers()
    let active = true
    void configureTypeScriptLanguage()
      .then((languageDefaults) => {
        if (!active) {
          return
        }
        typescriptDefaultsRef.current = languageDefaults
      })
      .catch(() => undefined)
    return () => {
      active = false
    }
  }, [])

  useEffect(() => {
    const host = hostRef.current
    if (!host) {
      return
    }
    const initial = latestPropsRef.current
    const surface =
      host.querySelector<HTMLElement>('[data-monaco-surface]') ?? host
    const initialAriaLabel = translateAriaLabel(initial.ariaLabel, t)
    const monacoEditor = createEditor(surface, {
      value: initial.value,
      language: initial.language,
      readOnly: initial.readOnly,
      onChange: (value) => latestPropsRef.current.onChange?.(value),
      onMount: (handle) => latestPropsRef.current.onMount?.(handle),
      ariaLabel: initialAriaLabel,
      autoFocus: initial.autoFocus ?? false,
    })
    editorRef.current = monacoEditor.editor
    return monacoEditor.dispose
  }, [t])

  useEffect(() => {
    const editor = editorRef.current
    if (!editor) {
      return
    }
    const model = editor.getModel()
    applyEditorValue(editor, props.value)
    editor.updateOptions({ readOnly: Boolean(props.readOnly) })
    if (model) {
      monaco.editor.setModelLanguage(
        model,
        languageIds[props.language ?? 'javascript']
      )
    }
    editor.updateOptions({ ariaLabel: translateAriaLabel(props.ariaLabel, t) })
  }, [props.ariaLabel, props.language, props.readOnly, props.value, t])

  useEffect(() => {
    const defaults = typescriptDefaultsRef.current
    if (!props.typesLib || props.language === 'json' || !defaults) {
      return
    }
    return registerTypesLib(props.typesLib, defaults)
  }, [props.language, props.typesLib])

  useEffect(() => {
    applyTheme(resolvedTheme)
  }, [resolvedTheme])

  const editorClassName = props.readOnly ? undefined : 'monaco-editor-input'

  return (
    <div
      ref={hostRef}
      data-editor-theme={resolvedTheme}
      className={cn(
        'border-input bg-background overflow-hidden rounded-lg border',
        editorClassName,
        props.className
      )}
      style={{
        height: props.className ? undefined : (props.minHeight ?? '9rem'),
      }}
    >
      <div data-monaco-surface className='h-full min-h-36 w-full' />
      <span className='sr-only' aria-live='polite'>
        {t('Loading')}
      </span>
    </div>
  )
}
