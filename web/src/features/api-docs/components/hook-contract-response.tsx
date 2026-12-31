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
import { HookStage } from './hook-section'

export function ResponseExamples() {
  const { t } = useTranslation()
  return (
    <HookStage title='response'>
      <p>{t('hooksGuide.learn.response')}</p>
      <HookCode
        title='response.ts'
        code={`response.on({ family: 'conversation' }).addHook(it => {
  if (it.body) it.body.source = 'gateway'
})`}
      />
      <p>{t('hooksGuide.stage.response.cost')}</p>
    </HookStage>
  )
}

export function ObserveExamples() {
  const { t } = useTranslation()
  return (
    <HookStage title='stream'>
      <p>{t('hooksGuide.stage.observe.body')}</p>
      <HookCode
        title='stream.ts'
        code={`stream.frame.on().addHook((_, ctx) => {
  ctx.state.frames = Number(ctx.state.frames ?? 0) + 1
})
stream.on().addHook((_, ctx) => ({
  action: 'annotate',
  note: String(ctx.state.frames ?? 0),
}))`}
      />
    </HookStage>
  )
}

export function RedactExamples() {
  const { t } = useTranslation()
  return (
    <HookStage title='redaction'>
      <p>{t('hooksGuide.stage.redact.body')}</p>
      <HookCode
        title='redaction.ts'
        code={`redaction.on().addHook(input => {
  for (const item of input.items) {
    const start = item.text.indexOf('TCK-1024')
    if (start >= 0) {
      input.matches.push({ id: item.id, start, end: start + 8, label: 'TICKET' })
    }
  }
})`}
      />
    </HookStage>
  )
}

export function UpstreamExamples() {
  const { t } = useTranslation()
  return (
    <HookStage title='upstream'>
      <p>{t('hooksGuide.stage.upstream.body')}</p>
      <HookCode
        title='upstream.ts'
        code={`upstream.request.on().addHook(it => { it.body.temperature = 0.2 })
upstream.error.on({status_code:503}).addHook(() => ({action:'retry'}))`}
      />
    </HookStage>
  )
}
