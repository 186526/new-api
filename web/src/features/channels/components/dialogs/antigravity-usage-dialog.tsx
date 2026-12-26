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

import { Progress } from '@/components/ui/progress'
import { formatTimestampToDate } from '@/lib/format'

import { getAntigravityUsage, type AntigravityUsageBucket } from '../../api'
import {
  ChannelUsageDialog,
  type ChannelUsageDialogProps,
  UsageEmptyState,
} from './channel-usage-dialog'

function resetTimestamp(value?: string): number | undefined {
  if (!value) return undefined
  const parsed = Date.parse(value)
  if (Number.isNaN(parsed)) return undefined
  return Math.floor(parsed / 1000)
}

function bucketLabel(bucket: AntigravityUsageBucket): string {
  return (
    bucket.display_name?.trim() ||
    bucket.model_id?.trim() ||
    bucket.bucket_id?.trim() ||
    '-'
  )
}

export function AntigravityUsageDialog(props: ChannelUsageDialogProps) {
  const { t } = useTranslation()
  return (
    <ChannelUsageDialog
      {...props}
      title={t('Antigravity usage')}
      queryKey='antigravity-usage'
      load={getAntigravityUsage}
      contentClassName='sm:max-w-2xl'
    >
      {(usage, percent) =>
        usage.groups?.length ? (
          usage.groups.map((group, groupIndex) => (
            <section
              key={group.display_name ?? groupIndex}
              className='space-y-3'
            >
              <div>
                <h3 className='text-sm font-medium'>
                  {group.display_name || t('Models')}
                </h3>
                {group.description && (
                  <p className='text-muted-foreground mt-1 text-xs'>
                    {group.description}
                  </p>
                )}
              </div>
              <div className='space-y-4'>
                {group.buckets.map((bucket, bucketIndex) => {
                  const remaining = Math.min(
                    1,
                    Math.max(0, bucket.remaining_fraction)
                  )
                  const resetTime = resetTimestamp(bucket.reset_time)
                  return (
                    <div
                      key={bucket.bucket_id ?? bucket.model_id ?? bucketIndex}
                    >
                      <div className='flex items-baseline justify-between gap-2'>
                        <span className='text-sm'>{bucketLabel(bucket)}</span>
                        <span className='text-sm font-medium'>
                          {percent.format(remaining)}
                        </span>
                      </div>
                      <Progress
                        value={remaining * 100}
                        aria-label={`${bucketLabel(bucket)}: ${percent.format(remaining)}`}
                        className='mt-1'
                      />
                      <div className='text-muted-foreground mt-1 flex flex-wrap justify-between gap-2 text-xs'>
                        <span>{bucket.window ?? ''}</span>
                        {resetTime !== undefined && (
                          <span>
                            {t('Reset at:')} {formatTimestampToDate(resetTime)}
                          </span>
                        )}
                      </div>
                      {bucket.description && (
                        <p className='text-muted-foreground mt-1 text-xs'>
                          {bucket.description}
                        </p>
                      )}
                    </div>
                  )
                })}
              </div>
            </section>
          ))
        ) : (
          <UsageEmptyState />
        )
      }
    </ChannelUsageDialog>
  )
}
