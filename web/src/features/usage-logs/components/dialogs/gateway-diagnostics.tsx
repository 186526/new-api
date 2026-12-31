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
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { LogSnapshotDiff } from '@/features/playground/components/replay/snapshot-diff'
import { replayId } from '@/features/playground/lib/replay-api'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { LogOtherData } from '../../types'
import { DetailRow, DetailSection } from './log-detail-layout'

const virtualRoute = z.object({
  name: z.string(),
  model: z.string(),
  reason: z.string(),
  removed_pairs: z.int().nonnegative(),
})
export type VirtualRoute = z.infer<typeof virtualRoute>

function RouteReport({ route }: { route: VirtualRoute }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const reasons: Record<string, string> = {
    title: t('Title generation'),
    simple: t('Simple task'),
    complex: t('Complex task'),
    strong_fallback: t('Strong model fallback'),
    hook: t('Script'),
    socket_binding: t('WebSocket binding'),
  }
  return (
    <DetailSection label={t('Route')}>
      <DetailRow label={t('Virtual model')} value={route.name} mono />
      <DetailRow label={t('Selected model')} value={route.model} mono />
      <DetailRow
        label={t('Reason')}
        value={reasons[route.reason] ?? t('Unknown')}
      />
      <DetailRow
        label={t('Removed tool pairs')}
        value={formatNumber(route.removed_pairs, locale)}
      />
    </DetailSection>
  )
}

const change = z.object({
  kind: z.string(),
  path: z.string().optional(),
  shared_blocks: z.int(),
})
const cacheBreak = z.object({
  input: change,
  output: change,
  cache_read_tokens: z.number().nullish(),
  key_changed: z.boolean(),
  channel_changed: z.boolean(),
  model_changed: z.boolean(),
  protocol_changed: z.boolean(),
})
export type CacheBreak = z.infer<typeof cacheBreak>

function PrefixChange(props: { value: CacheBreak['input'] }) {
  const { t, i18n } = useTranslation()
  const labels: Record<string, string> = {
    first: t('First request'),
    unavailable: t('Unavailable'),
    unchanged: t('Unchanged'),
    appended: t('Appended'),
    removed: t('Removed'),
    tools_changed: t('Tools changed'),
    tools_reordered: t('Tool order changed'),
    system_changed: t('System prompt changed'),
    message_changed: t('Message changed'),
  }
  const item = props.value
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (
    <>
      {labels[item.kind] ?? item.kind} {item.path && <code>{item.path}</code>}
      <span className='text-muted-foreground'>
        {' '}
        ·{' '}
        {t('Shared blocks: {{total}}', {
          total: formatNumber(item.shared_blocks, locale),
        })}
      </span>
    </>
  )
}

function CacheReport({ report }: { report: CacheBreak }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const changes = [
    report.key_changed && t('Key'),
    report.channel_changed && t('Channel'),
    report.model_changed && t('Model'),
    report.protocol_changed && t('Protocol'),
  ].filter(Boolean)
  return (
    <DetailSection label={t('Cache comparison')}>
      <DetailRow
        label={t('Input')}
        value={<PrefixChange value={report.input} />}
      />
      <DetailRow
        label={t('Outbound request')}
        value={<PrefixChange value={report.output} />}
      />
      <DetailRow
        label={t('Cache read tokens')}
        value={
          report.cache_read_tokens == null
            ? '—'
            : formatNumber(report.cache_read_tokens, locale)
        }
      />
      {!!changes.length && (
        <DetailRow label={t('Changed')} value={changes.join(' · ')} />
      )}
    </DetailSection>
  )
}

function ReplayLinks({ id }: { id: string }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <DetailSection label={t('Replay')}>
      <DetailRow label={t('Snapshot ID')} value={id} mono />
      <div className='flex flex-wrap items-center gap-3'>
        <Button
          type='button'
          variant='outline'
          size='sm'
          aria-expanded={open}
          onClick={() => setOpen(!open)}
        >
          {open ? t('Hide changes') : t('View changes')}
        </Button>
        <Link
          to='/playground'
          search={{ mode: 'replay', replay_id: id }}
          className='text-primary text-xs font-medium underline underline-offset-4'
        >
          {t('Import to Playground')}
        </Link>
      </div>
      {open && <LogSnapshotDiff id={id} />}
    </DetailSection>
  )
}

export function GatewayDiagnostics(props: {
  isAdmin: boolean
  other: LogOtherData | null
}) {
  const { t } = useTranslation()
  if (!props.isAdmin) return null
  const admin = props.other?.admin_info
  const route = virtualRoute.safeParse(admin?.virtual_model)
  const report = cacheBreak.safeParse(admin?.cache_break)
  const id = replayId.safeParse(admin?.replay_id)
  return (
    <>
      {admin?.decision && (
        <DetailSection label={t('Decision diagnostics')}>
          <pre className='max-h-64 overflow-y-auto text-xs break-all whitespace-pre-wrap'>
            {JSON.stringify(admin.decision, null, 2)}
          </pre>
        </DetailSection>
      )}
      {route.success && <RouteReport route={route.data} />}
      {report.success && <CacheReport report={report.data} />}
      {id.success && <ReplayLinks key={id.data} id={id.data} />}
    </>
  )
}
