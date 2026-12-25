import { useTranslation } from 'react-i18next'

import { HookCode } from './hook-code'
import { HookStage } from './hook-section'

export function ResponseExamples() {
  const { t } = useTranslation()
  return (
    <HookStage
      title={t('hooksGuide.stage.response', { defaultValue: 'responseHook' })}
    >
      <p className='text-muted-foreground'>
        {t('hooksGuide.stage.response.body', {
          defaultValue:
            'Runs on a complete, non-streaming answer before the gateway returns it. Return pass to keep it, rewrite to replace it, or reject to replace it with a 4xx error. A streamed answer is only observed at its final event, so it cannot be rewritten or refused.',
        })}
      </p>
      <HookCode
        title='filter.js'
        code={`function responseHook(input) {
  const text = input.body?.choices?.[0]?.message?.content ?? ''
  if (text.includes('internal-only')) {
    return { action: 'reject', status: 422, message: 'The answer was withheld.' }
  }
  return { action: 'pass' }
}`}
      />
      <p className='text-muted-foreground'>
        {t('hooksGuide.stage.response.cost', {
          defaultValue:
            'The model has already answered and billed by the time this stage runs, so a rejection charges the request as usual.',
        })}
      </p>
    </HookStage>
  )
}

export function ObserveExamples() {
  const { t } = useTranslation()
  return (
    <HookStage
      title={t('hooksGuide.stage.observe', { defaultValue: 'observeHook' })}
    >
      <p className='text-muted-foreground'>
        {t('hooksGuide.stage.observe.body', {
          defaultValue:
            'Runs once when a streamed answer ends. Return annotate with a note to attach it to the request log. A stream is never held back for the script.',
        })}
      </p>
      <HookCode
        title='observe.js'
        code={`function observeHook(input) {
  return { action: 'annotate', note: input.terminal.text.slice(0, 160) }
}`}
      />
    </HookStage>
  )
}

export function RedactExamples() {
  const { t } = useTranslation()
  return (
    <HookStage
      title={t('hooksGuide.stage.redact', { defaultValue: 'redactHook' })}
    >
      <p className='text-muted-foreground'>
        {t('hooksGuide.stage.redact.body', {
          defaultValue:
            'Reads every request string in input.items and answers spans to hide. start is included and end is excluded, both counted in UTF-16 units, where one Han character is 1 and one emoji is 2. The gateway performs the replacement, so the script never sees or writes the placeholder.',
        })}
      </p>
      <HookCode
        title='redact.js'
        code={`function redactHook(input) {
  const matches = []
  for (const item of input.items) {
    const index = item.text.indexOf('TCK-')
    if (index >= 0) {
      matches.push({ id: item.id, start: index, end: index + 8, label: 'TICKET' })
    }
  }
  return { matches }
}`}
      />
      <p className='text-muted-foreground'>
        {t('hooksGuide.stage.redact.example', {
          defaultValue:
            'In "明日 🙂 TCK-1024" the emoji uses two units, so TCK- starts at 5. A span a built-in credential rule already matched keeps that rule, and a restorable flag never applies to it.',
        })}
      </p>
    </HookStage>
  )
}

export function UpstreamExamples() {
  const { t } = useTranslation()
  return (
    <HookStage
      title={t('hooksGuide.stage.upstream', {
        defaultValue: 'upstreamRequestHook and upstreamErrorHook',
      })}
    >
      <p className='text-muted-foreground'>
        {t('hooksGuide.stage.upstream.body', {
          defaultValue:
            'Administrator scripts bound to one channel may touch the request after it is translated and before it is sent, or reclassify an error the upstream returned. Authentication headers, X-Forwarded-* and Host are removed before the script runs and cannot be written back; the request stage may change the body and append X-* headers only. This covers the standard HTTP adapters, not WebSocket or file uploads.',
        })}
      </p>
      <HookCode
        title='upstream.js'
        code={`function upstreamRequestHook(input) {
  const body = JSON.parse(input.body)
  body.reasoning = { effort: 'low' }
  return { action: 'rewrite', body: JSON.stringify(body) }
}

function upstreamErrorHook(input) {
  if (input.upstream.status_code === 400 && input.upstream.body.includes('rate_limit')) {
    return { action: 'retry' }
  }
  return { action: 'pass' }
}`}
      />
    </HookStage>
  )
}
