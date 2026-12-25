import { useTranslation } from 'react-i18next'

import {
  redactSpanText,
  type PlaygroundHookMode,
  type PlaygroundHookRedactMatch,
  type PlaygroundHookResponseResult,
  type PlaygroundHookResult,
} from '../../lib/playground-hook'

export function PlaygroundHookResultView(props: {
  mode: PlaygroundHookMode
  result: PlaygroundHookResult
  durationMs: number
  redactText: string
}) {
  const { t } = useTranslation()
  return (
    <section
      aria-label={t('Result')}
      className='border-border bg-muted/20 flex flex-col gap-2 rounded-lg border p-3'
    >
      {props.mode === 'redact' ? (
        <RedactResult
          matches={Array.isArray(props.result) ? props.result : []}
          text={props.redactText}
        />
      ) : (
        <DecisionResult result={props.result} />
      )}
      <p className='text-muted-foreground text-xs'>
        {t('Took {{ms}} ms', { ms: props.durationMs })}
      </p>
    </section>
  )
}

function DecisionResult(props: { result: PlaygroundHookResult }) {
  const { t } = useTranslation()
  if (Array.isArray(props.result)) return null
  const result = props.result as PlaygroundHookResponseResult & {
    model?: string
    prefer_model?: string
    prefer_group?: string
  }
  return (
    <>
      <p className='text-sm'>
        <span className='text-muted-foreground'>{t('Action')}: </span>
        <span className='font-mono'>{result.action ?? 'pass'}</span>
      </p>
      {result.message && <p className='text-sm'>{result.message}</p>}
      {result.model && (
        <p className='text-sm'>
          <span className='text-muted-foreground'>{t('Model')}: </span>
          <span className='font-mono'>{result.model}</span>
        </p>
      )}
      {result.prefer_model && (
        <p className='text-sm'>
          <span className='font-mono'>prefer_model: </span>
          {result.prefer_model}
        </p>
      )}
      {result.prefer_group && (
        <p className='text-sm'>
          <span className='font-mono'>prefer_group: </span>
          {result.prefer_group}
        </p>
      )}
      <pre className='bg-background max-h-64 overflow-auto rounded-md border p-2 text-xs'>
        {JSON.stringify(props.result, null, 2)}
      </pre>
    </>
  )
}

function RedactResult(props: {
  matches: PlaygroundHookRedactMatch[]
  text: string
}) {
  const { t } = useTranslation()
  if (props.matches.length === 0) {
    return <p className='text-sm'>{t('No match')}</p>
  }
  return (
    <ul className='flex flex-col gap-1 text-sm'>
      {props.matches.map((match) => (
        <li
          key={`${match.id}-${match.start}-${match.end}`}
          className='flex flex-col'
        >
          <span className='font-mono text-xs'>
            {match.label} [{match.start}, {match.end})
          </span>
          <span className='text-muted-foreground text-xs'>
            {redactSpanText(props.text, match.start, match.end)}
          </span>
        </li>
      ))}
    </ul>
  )
}
