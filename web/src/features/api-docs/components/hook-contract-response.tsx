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
import { HookCode } from './hook-code'
import { HookStage } from './hook-section'

export function ResponseExamples() {
  return (
    <HookStage title='response'>
      <HookCode
        title='hook.ts'
        code={`response.on({family:'conversation'}).addHook((it,ctx) => {
  if (it.body && ctx.state.annotate) it.body.source = 'gateway'
})`}
      />
    </HookStage>
  )
}

export function ObserveExamples() {
  return (
    <HookStage title='stream'>
      <HookCode
        title='hook.ts'
        code={`stream.frame.on().addHook((_,ctx) => {
  ctx.state.frames = Number(ctx.state.frames ?? 0) + 1
})
stream.on().addHook(it => ({action:'annotate',note:it.finish_reason ?? ''}))`}
      />
    </HookStage>
  )
}

export function RedactExamples() {
  return (
    <HookStage title='redaction'>
      <HookCode
        title='hook.ts'
        code={`redaction.on().addHook(it => {
  for (const item of it.items) {
    const start = item.text.indexOf('TCK-1024')
    if (start >= 0) it.matches.push({id:item.id,start,end:start+8,label:'TICKET'})
  }
})`}
      />
    </HookStage>
  )
}

export function UpstreamExamples() {
  return (
    <HookStage title='upstream'>
      <HookCode
        title='hook.ts'
        code={`upstream.request.on().addHook(it => { it.body.temperature = 0.2 })
upstream.error.on({status_code:503}).addHook(() => ({action:'retry'}))`}
      />
    </HookStage>
  )
}
