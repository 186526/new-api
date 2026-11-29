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
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { countChatResponsesCoverage } from '@/features/channels/api'
import type { ChatResponsesPolicyDraft } from '@/features/channels/lib/endpoint-support'
import { useDebounce } from '@/hooks/use-debounce'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { tryJsonParse } from '../utils/json-parser'

function isPolicyDraft(value: unknown): value is ChatResponsesPolicyDraft {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

// ChatResponsesCoveragePreview counts the channels the policy being edited
// selects. The draft travels with the request, so an unsaved edit is counted
// against the saved values it leaves out; the server decides every count,
// because the upgrade also depends on the channel type whitelist.
export function ChatResponsesCoveragePreview(props: { policyText: string }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const debouncedText = useDebounce(props.policyText, 500)
  const parsed = tryJsonParse<unknown>(debouncedText)
  const draft =
    parsed.success && isPolicyDraft(parsed.data) ? parsed.data : null

  const { data, isFetching, isError } = useQuery({
    // The debounced text is the key part: the draft object is rebuilt on every
    // render, so keying on it would refetch on each one.
    queryKey: ['channels', 'chat-responses-coverage', debouncedText],
    queryFn: ({ signal }) => countChatResponsesCoverage(draft ?? {}, signal),
    enabled: draft !== null,
    staleTime: 60_000,
    retry: false,
    meta: { errorToast: false },
  })

  if (isError) {
    return (
      <p role='status' className='text-muted-foreground text-xs'>
        {t('Failed to count channels.')}
      </p>
    )
  }
  if (!data) return null

  const rows = [
    {
      key: 'upgrade',
      label: t('Channels that will upgrade'),
      value: data.upgrade_channels,
    },
    {
      key: 'policy-only',
      // The server counts a channel here when the policy selects it and a model
      // matches, but IsChatResponsesUpgradeChannelType rejects its type. That
      // includes advancedcustom, whose type does serve Responses but converts
      // per route, so the label names the whitelist rather than the protocol.
      label: t('Matched, but the channel type is outside the upgrade list'),
      value: data.policy_only_channels,
    },
    {
      key: 'skipped',
      // The server counts a channel here when IsChannelEnabled is false or no
      // model matches a pattern, so the label carries both halves of the OR.
      label: t(
        'Channels the policy does not enable, or whose models match no pattern'
      ),
      value: data.skipped_channels,
    },
  ] as const

  return (
    <div className='border-border/60 bg-muted/10 space-y-2 rounded-lg border p-3'>
      <p className='text-sm font-medium'>
        {t('Upgrade coverage across {{count}} enabled channels', {
          count: formatNumber(data.total_channels, locale),
        })}
      </p>
      <dl className='grid gap-1 text-xs'>
        {rows.map((row) => (
          <div
            key={row.key}
            className='flex items-baseline justify-between gap-4'
          >
            <dt className='text-muted-foreground'>{row.label}</dt>
            <dd className='font-medium tabular-nums'>
              {formatNumber(row.value, locale)}
            </dd>
          </div>
        ))}
      </dl>
      {isFetching && (
        <p role='status' className='text-muted-foreground text-xs'>
          {t('Counting...')}
        </p>
      )}
    </div>
  )
}
