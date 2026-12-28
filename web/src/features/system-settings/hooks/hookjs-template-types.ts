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
export type HookTemplate = {
  name: string
  render: () => string
}

export const hookTemplates: HookTemplate[] = [
  {
    name: 'request',
    render: () => `request.on().addHook(() => ({ action: 'pass' }))`,
  },
  {
    name: 'session.usage',
    render: () => `request.on({family: 'conversation', model: 'gpt-6.3-astra'})
  .where((_, ctx) => {
    const usage = ctx.session?.usage
    return usage !== undefined && (usage.costUsd >= 5 || usage.totalTokens >= 500_000)
  })
  .addHook(it => { it.model = 'deepseek-v4.1-flash' })`,
  },
  {
    name: 'response',
    render: () => `response.on().addHook(() => ({ action: 'pass' }))`,
  },
  {
    name: 'redaction',
    render: () => `redaction.on().addHook(() => ({ matches: [] }))`,
  },
  {
    name: 'stream',
    render: () =>
      `stream.on().addHook(it => ({ action: 'annotate', note: it.finish_reason ?? '' }))`,
  },
]
