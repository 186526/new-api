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

import { Badge } from '@/components/ui/badge'

import { getChannelEndpointSupport } from '../api'
import { channelsQueryKeys } from '../lib/channel-actions'
import { PROTOCOL_LABELS } from '../lib/endpoint-support'

// ChannelEndpointSupportNotice shows which inbound protocols the saved channel
// converts. Every cell comes from the server's EndpointSupportFor table; this
// component only renders it, because an operator cannot change a cell and a
// second table here would drift from the one the relay handlers consult.
export function ChannelEndpointSupportNotice(props: {
  channelId: number | null
  enabled: boolean
}) {
  const { t } = useTranslation()
  const { data, isError } = useQuery({
    queryKey: channelsQueryKeys.endpointSupport(props.channelId ?? 0),
    queryFn: ({ signal }) =>
      getChannelEndpointSupport(props.channelId ?? 0, signal),
    enabled: props.enabled && Boolean(props.channelId),
    staleTime: 5 * 60_000,
    retry: false,
    meta: { errorToast: false },
  })

  if (isError) {
    return (
      <p role='status' className='text-muted-foreground text-xs'>
        {t('Endpoint support is unavailable.')}
      </p>
    )
  }
  if (!data) return null

  const supported = Object.entries(PROTOCOL_LABELS).filter(
    ([key]) => data[key as keyof typeof PROTOCOL_LABELS]
  )

  return (
    <div className='space-y-1'>
      <p className='text-sm font-medium'>{t('Native endpoint support')}</p>
      <div className='flex flex-wrap items-center gap-2'>
        {supported.length === 0 ? (
          <span className='text-muted-foreground text-xs'>
            {t('No native text endpoint.')}
          </span>
        ) : (
          supported.map(([key, label]) => (
            <Badge key={key} variant='secondary'>
              {t(label)}
            </Badge>
          ))
        )}
      </div>
    </div>
  )
}
