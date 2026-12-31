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
import { useTranslation } from 'react-i18next'

import { buildHookChatCompletion } from '../lib/hook-samples'
import { HookCode } from './hook-code'
import {
  ObserveExamples,
  RedactExamples,
  ResponseExamples,
  UpstreamExamples,
} from './hook-contract-response'
import { PolicyExamples } from './hook-policy'
import { HookSection, HookStage } from './hook-section'

const PONG = buildHookChatCompletion('pong').replaceAll('\n', '\n    ')

function RequestExamples() {
  const { t } = useTranslation()
  return (
    <HookStage title='request'>
      <p>{t('hooksGuide.stage.request.body')}</p>
      <HookCode
        title='reject.ts'
        code={`request.on()
  .where((_, ctx) => ctx.request.context_chars > 200_000)
  .addHook(() => ({ action: 'reject', status: 413 }))`}
      />
      <p>{t('hooksGuide.stage.request.respond')}</p>
      <HookCode
        title='respond.ts'
        code={`request.on({ protocol: 'openai', family: 'conversation' })
  .where(it => it.messages?.[0]?.content === 'ping')
  .addHook(() => ({
    action: 'respond',
    body: ${PONG},
  }))`}
      />
    </HookStage>
  )
}

function RoutingExamples() {
  const { t } = useTranslation()
  return (
    <HookStage
      title={t('hooksGuide.stage.routing', { defaultValue: 'Routing hints' })}
    >
      <p className='text-muted-foreground'>
        {t('hooksGuide.stage.routing.body', {
          defaultValue:
            'Instead of writing a model name with rewrite, ask the gateway to prefer one. The preference applies only when the key and the group allow the named model, so a hint can never reach a model the key could not call directly.',
        })}
      </p>
      <HookCode
        title='prefer.ts'
        code={`request.on({family:'conversation'}).addHook((it,ctx) => {
  if (!ctx.request.has_tools && ctx.request.context_chars < 4000) {
    return { action: 'pass', prefer_model: 'gpt-4o-mini' }
  }
  return { action: 'pass' }
})`}
      />
    </HookStage>
  )
}

export function HookContractSection() {
  const { t } = useTranslation()
  return (
    <HookSection id='hooks-events' title={t('hooksGuide.learn.events')}>
      <RequestExamples />
      <RoutingExamples />
      <HookStage title={t('hooksGuide.policy.title')}>
        <PolicyExamples />
      </HookStage>
      <ResponseExamples />
      <ObserveExamples />
      <RedactExamples />
      <UpstreamExamples />
    </HookSection>
  )
}
