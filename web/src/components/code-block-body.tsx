import type { CSSProperties } from 'react'

import { MonacoEditor } from '@/components/monaco-editor'

export type CodeBlockLanguage =
  | 'javascript'
  | 'json'
  | 'typescript'
  | 'plaintext'

type CodeBlockBodyProps = {
  ariaLabel: string
  autoFocus?: boolean
  language: CodeBlockLanguage
  onChange?: (value: string) => void
  minHeight: string
  readOnly?: boolean
  value: string
}

/**
 * One code surface for blocks and inline editors: Monaco measures and renders
 * the text, while jsdom falls back to the textarea facade so tests keep
 * querying the value instead of a canvas.
 */
export function CodeBlockBody(props: CodeBlockBodyProps) {
  if (props.language === 'plaintext') {
    return (
      <pre
        aria-label={props.ariaLabel}
        className='min-h-(--code-editor-min-height) overflow-x-auto px-3 py-3 font-mono text-xs leading-6'
        role='textbox'
        style={{ '--code-editor-min-height': props.minHeight } as CSSProperties}
        tabIndex={0}
      >
        <code>{props.value}</code>
      </pre>
    )
  }
  return (
    <MonacoEditor
      value={props.value}
      language={props.language}
      readOnly={props.readOnly}
      onChange={props.onChange}
      autoFocus={props.autoFocus}
      minHeight={props.minHeight}
      ariaLabel={props.ariaLabel}
      className='rounded-none border-0'
    />
  )
}
