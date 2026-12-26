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

import { HookCode } from './hook-code'

export function PolicyExamples() {
  const { t } = useTranslation()
  return (
    <>
      <p className='text-muted-foreground'>
        {t('hooksGuide.stage.policy.body', {
          defaultValue:
            'A request answer may also carry policy, a per-request override of gateway behaviour: safeguard set to force or skip, max_retries from 0 to 3, and timeout_ms from 5000 to 300000. A user script may only tighten a value the gateway already applies.',
        })}
      </p>
      <HookCode
        title='policy.ts'
        code={`request.on({family:'conversation'}).addHook((it,ctx) => {
  return {
    action: 'pass',
    policy: { safeguard: 'force', max_retries: 1 }
  }
})`}
      />
      <p className='text-muted-foreground'>
        {t('hooksGuide.stage.policy.notes', {
          defaultValue:
            'skip is honoured only when the request declares tools and an administrator has turned the classifier on; force does nothing while the classifier is off. max_retries shortens the retry loop of this request in /v1, the Responses WebSocket and the task plugin call. timeout_ms is accepted by the contract but the relay does not change the upstream wait for it.',
        })}
      </p>
    </>
  )
}

export function PlaygroundNote() {
  const { t } = useTranslation()
  return (
    <p className='text-muted-foreground'>
      {t('hooksGuide.playground.body', {
        defaultValue:
          'In the Playground chat, Temporary hook runs a draft against the request it is about to send. The run calls /pg/hookjs/test with the user limits, stores nothing and charges nothing, and the answer shows the action, the body and any span a redaction script found.',
      })}
    </p>
  )
}
