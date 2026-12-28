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
  lazy,
  Suspense,
  useEffect,
  useRef,
  type ReactNode,
  type AriaAttributes,
} from 'react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import { isMonacoFacadeEnabled } from './monaco-test-mode'

type MonacoEditorLanguage = 'javascript' | 'json' | 'typescript'

export type HookScope = 'global' | 'user'

type MonacoEditorMarker = {
  line: number
  message: string
}

export type MonacoEditorHandle = {
  focus: () => void
  /** Scroll the line into view and place the cursor at its first column. */
  revealLine: (line: number) => void
  getMarkers: () => MonacoEditorMarker[]
}

export type MonacoEditorProps = {
  value: string
  language?: MonacoEditorLanguage
  readOnly?: boolean
  onChange?: (value: string) => void
  onBlur?: () => void
  onCursorChange?: (position: { line: number; column: number }) => void
  placeholder?: string
  ariaInvalid?: AriaAttributes['aria-invalid']
  ariaDescribedBy?: string
  /** The caller can provide an editable field during lazy loading. */
  fallback?: ReactNode
  escapeNewlines?: boolean
  hookScope?: HookScope
  errorLine?: number
  onMount?: (editor: MonacoEditorHandle) => void
  className?: string
  minHeight?: string
  /** Height the editor measures against; defaults to minHeight. */
  height?: string
  ariaLabel?: string
  /** Focus after Monaco finishes loading. */
  autoFocus?: boolean
}

const MonacoImpl = lazy<React.ComponentType<MonacoEditorProps>>(() =>
  import('./monaco-editor.impl').then((module) => ({
    default: module.MonacoEditorImpl,
  }))
)
// jsdom has no layout engine, so Monaco cannot measure an editor in Vitest.
// The facade keeps component tests focused on the public value and event
// contract while the production build always loads the real implementation.
const MonacoEditorFacade = (props: MonacoEditorProps) => (
  <div
    data-testid='monaco-editor-facade'
    className={cn(
      'monaco-editor-facade',
      props.readOnly ? undefined : 'monaco-editor-input',
      props.className
    )}
    style={{
      minHeight: props.minHeight,
      height: props.height,
    }}
  >
    <textarea
      className={cn(
        'border-input bg-background h-full min-h-[9rem] w-full resize-y rounded-lg border p-3 font-mono text-xs outline-none',
        props.readOnly ? undefined : 'monaco-editor-input'
      )}
      value={props.value}
      readOnly={props.readOnly}
      aria-label={props.ariaLabel}
      onChange={(event) => {
        if (!props.readOnly) {
          props.onChange?.(event.target.value)
        }
      }}
    />
  </div>
)

const testHandle: MonacoEditorHandle = {
  focus: () => undefined,
  revealLine: () => undefined,
  getMarkers: () => [],
}

// Monaco's own UI is English, so the loading text is translated here.
function MonacoLoadingPlaceholder(props: {
  className?: string
  minHeight?: string
}) {
  const { t } = useTranslation()
  return (
    <div
      role='status'
      aria-busy='true'
      className={cn(
        'border-input bg-muted/20 flex items-center justify-center rounded-lg border',
        props.className
      )}
      style={{ minHeight: props.minHeight ?? '9rem' }}
    >
      <span
        aria-hidden='true'
        className='bg-muted-foreground/50 size-2 animate-pulse rounded-full'
      />
      <span className='sr-only'>{t('Loading')}</span>
    </div>
  )
}

export function MonacoEditor(props: MonacoEditorProps) {
  const onMountRef = useRef(props.onMount)
  onMountRef.current = props.onMount
  useEffect(() => {
    if (isMonacoFacadeEnabled() && props.fallback === undefined) {
      onMountRef.current?.(testHandle)
    }
  }, [props.fallback])
  if (isMonacoFacadeEnabled()) {
    if (props.fallback !== undefined) return props.fallback
    return <MonacoEditorFacade {...props} />
  }

  return (
    <Suspense
      fallback={
        props.fallback !== undefined ? (
          props.fallback
        ) : (
          <MonacoLoadingPlaceholder
            className={props.className}
            minHeight={props.height ?? props.minHeight}
          />
        )
      }
    >
      <MonacoImpl {...props} />
    </Suspense>
  )
}
