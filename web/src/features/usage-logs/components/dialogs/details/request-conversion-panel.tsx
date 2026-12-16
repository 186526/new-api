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
import { Check, Copy, Route } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'

import type { UsageLog } from '../../../data/schema'
import type { LogOtherData } from '../../../types'
import { DetailRow, DetailSection } from '../log-detail-layout'

// Request conversion (admin only, not for refund)
export function RequestConversionPanel(props: {
  log: UsageLog
  other: LogOtherData | null
  isAdmin: boolean
}) {
  const { t } = useTranslation()
  const { copiedText, copyToClipboard } = useCopyToClipboard({ notify: false })
  const other = props.other

  const conversionChain =
    other && Array.isArray(other.request_conversion)
      ? other.request_conversion.filter(Boolean)
      : []
  const conversionLabel =
    conversionChain.length <= 1
      ? t('Native format')
      : conversionChain.join(' -> ')
  const showConversion =
    props.isAdmin &&
    props.log.type !== 6 &&
    (other?.request_path || conversionChain.length > 0)

  if (!showConversion) return null

  return (
    <DetailSection label={t('Request Conversion')}>
      <div className='relative min-w-0'>
        <Button
          variant='ghost'
          size='sm'
          className='absolute top-0 right-0 h-5 w-5 p-0'
          onClick={() => copyToClipboard(conversionLabel)}
          title={t('Copy to clipboard')}
          aria-label={t('Copy to clipboard')}
        >
          {copiedText === conversionLabel ? (
            <Check className='size-3 text-green-600' />
          ) : (
            <Copy className='size-3' />
          )}
        </Button>
        <div className='min-w-0 space-y-1 pr-6'>
          {other?.request_path && (
            <DetailRow label={t('Path')} value={other.request_path} mono />
          )}
          <div className='flex min-w-0 items-center gap-1.5 text-xs'>
            <Route
              className='text-muted-foreground size-3'
              aria-hidden='true'
            />
            <span className='min-w-0 break-all sm:wrap-break-word'>
              {conversionLabel}
            </span>
          </div>
        </div>
      </div>
    </DetailSection>
  )
}
