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
import { HookStage } from './hook-section'

const PONG = JSON.stringify(JSON.parse(buildHookChatCompletion('pong')))

function RequestExamples() {
  const { t } = useTranslation()
  return (
    <HookStage
      title={t('hooksGuide.stage.request', { defaultValue: 'requestHook' })}
    >
      <p className='text-muted-foreground'>
        {t('hooksGuide.stage.request.body', {
          defaultValue:
            'Runs before the request leaves the gateway. Return pass to forward it unchanged, rewrite to send a different body or model, reject to answer with a 4xx error, or respond to answer with a 200 and a complete protocol object.',
        })}
      </p>
      <HookCode
        title='rewrite.js'
        code={`function requestHook(input) {
  const body = { ...input.body, temperature: 0.2 }
  return { action: 'rewrite', body }
}`}
      />
      <HookCode
        title='reject.js'
        code={`function requestHook(input) {
  if (input.info.context_chars > 100000) {
    return { action: 'reject', status: 413, message: 'Too long.' }
  }
  return { action: 'pass' }
}`}
      />
      <p className='text-muted-foreground'>
        {t('hooksGuide.stage.request.respond', {
          defaultValue:
            'For respond, the body must be a complete object: chat.completion with choices for OpenAI Chat, response with output for Responses, message with content for Claude, candidates for Gemini. The gateway does not charge model quota for an answer a script wrote.',
        })}
      </p>
      <HookCode
        title='respond.js'
        code={`function requestHook(input) {
  const messages = input.body?.messages ?? []
  if (messages[messages.length - 1]?.content === 'ping') {
    return { action: 'respond', body: PONG }
  }
  return { action: 'pass' }
}`.replace('PONG', PONG)}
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
        title='prefer.js'
        code={`function requestHook(input) {
  if (!input.info.has_tools && input.info.context_chars < 4000) {
    return { action: 'pass', prefer_model: 'gpt-4o-mini' }
  }
  return { action: 'pass' }
}`}
      />
    </HookStage>
  )
}

export function HookContractSection() {
  const { t } = useTranslation()
  return (
    <section
      id='contracts'
      aria-labelledby='contracts-heading'
      className='flex flex-col gap-6'
    >
      <h2
        id='contracts-heading'
        className='text-xl font-semibold tracking-tight'
      >
        {t('hooksGuide.contracts.title', {
          defaultValue: 'What each stage answers',
        })}
      </h2>
      <RequestExamples />
      <RoutingExamples />
      <ResponseExamples />
      <ObserveExamples />
      <RedactExamples />
      <UpstreamExamples />
    </section>
  )
}
