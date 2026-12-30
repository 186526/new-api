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
import { Maximize2, Minimize2 } from 'lucide-react'
import {
  lazy,
  Suspense,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
  type AriaAttributes,
} from 'react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import { isMonacoFacadeEnabled } from './monaco-test-mode'
import { Button } from './ui/button'

type MonacoEditorLanguage = 'javascript' | 'json' | 'typescript'

export type HookScope = 'global' | 'user' | `lifecycle-${string}`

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
function MonacoEditorFacade(props: MonacoEditorProps) {
  const input = useRef<HTMLTextAreaElement>(null)
  const onMount = useRef(props.onMount)
  onMount.current = props.onMount
  useEffect(() => {
    onMount.current?.({
      focus: () => input.current?.focus(),
      revealLine: () => undefined,
      getMarkers: () => [],
    })
  }, [])
  return (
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
        ref={input}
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

function EditorContent(props: MonacoEditorProps) {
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

export function MonacoEditor(props: MonacoEditorProps) {
  if (props.readOnly) return <EditorContent {...props} />
  return <EditableEditor {...props} />
}

function EditableEditor(props: MonacoEditorProps) {
  const { t } = useTranslation()
  const frame = useRef<HTMLDivElement>(null)
  const toggle = useRef<HTMLButtonElement>(null)
  const editor = useRef<MonacoEditorHandle | null>(null)
  const [expanded, setExpanded] = useState(false)
  const label = expanded ? t('Exit full screen') : t('Full screen')

  // Promote the same DOM node above transformed drawers without replacing the
  // text model, its selection, IME input or undo stack.
  useLayoutEffect(() => {
    const container = frame.current
    if (!expanded || !container) return
    if (typeof container.showPopover === 'function') {
      container.popover = 'manual'
      container.showPopover()
    }
    editor.current?.focus()
    return () => {
      if (container.popover === 'manual') {
        container.hidePopover()
        container.removeAttribute('popover')
      }
    }
  }, [expanded])

  const Icon = expanded ? Minimize2 : Maximize2
  return (
    <div
      ref={frame}
      className={cn(
        'relative min-w-0 shrink-0',
        props.height === '100%' && 'h-full',
        expanded &&
          'bg-background text-foreground fixed inset-0 z-[100] m-0 flex h-dvh w-screen flex-col overflow-hidden border-0 p-0'
      )}
      onKeyDown={(event) => {
        if (
          !expanded ||
          event.key !== 'Escape' ||
          event.defaultPrevented ||
          event.nativeEvent.isComposing
        ) {
          return
        }
        event.preventDefault()
        event.stopPropagation()
        setExpanded(false)
        editor.current?.focus()
      }}
    >
      <div
        className={
          expanded
            ? 'flex items-center justify-between gap-2 px-3 py-1'
            : 'absolute end-1 top-1 z-10'
        }
      >
        {expanded && (
          <span className='truncate text-sm'>
            {props.ariaLabel ?? t('Code editor')}
          </span>
        )}
        <Button
          ref={toggle}
          type='button'
          variant='outline'
          size='icon-sm'
          title={label}
          aria-label={label}
          onClick={() => {
            setExpanded(!expanded)
            if (expanded) editor.current?.focus()
          }}
          onKeyDown={(event) => {
            if (expanded && event.shiftKey && event.key === 'Tab') {
              event.preventDefault()
              editor.current?.focus()
            }
          }}
        >
          <Icon aria-hidden='true' />
        </Button>
      </div>
      <EditorContent
        {...props}
        height={expanded ? '100%' : props.height}
        minHeight={expanded ? '0' : props.minHeight}
        className={cn(
          props.className,
          expanded ? 'min-h-0 flex-1 rounded-none' : 'pe-9'
        )}
        onMount={(handle) => {
          editor.current = handle
          props.onMount?.(handle)
        }}
      />
      {/* Monaco handles indentation and completion first. Only focus leaving
          its last control reaches this boundary. */}
      {expanded && (
        <span
          className='sr-only'
          tabIndex={0}
          onFocus={() => toggle.current?.focus()}
        />
      )}
    </div>
  )
}
