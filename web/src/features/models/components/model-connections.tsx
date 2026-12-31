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

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { GroupBadge } from '@/components/group-badge'
import { StatusBadge } from '@/components/status-badge'
import { decisionProtocols } from '@/lib/decision-protocols'

import type { Model } from '../types'
import { ModelSquareStatus } from './model-square-status'

function DecisionConnections({ model }: { model: Model }) {
  const { t } = useTranslation()
  const rows = model.bound_channels?.flatMap(
    (channel) =>
      channel.decisions?.map((item) => ({ ...item, channel: channel.name })) ??
      []
  )
  if (!rows?.length) return null
  const mediaLabels: Record<string, string> = {
    image: t('Images'),
    audio: t('Audio'),
    video: t('Video'),
    remote: t('Remote images'),
    pdf: 'PDF',
    document: 'PDF',
    multipart: 'Multipart',
    none: t('None'),
  }
  const fallback = t('Default')
  return (
    <section className='space-y-3'>
      <h3 className='font-medium'>{t('Decision models')}</h3>
      <StaticDataTable
        data={rows}
        columns={[
          { id: 'channel', header: t('Channel'), cell: (row) => row.channel },
          { id: 'model', header: t('Model'), cell: (row) => row.model },
          {
            id: 'provider',
            header: t('Provider'),
            cell: (row) => row.provider,
          },
          {
            id: 'protocol',
            header: t('Protocol'),
            cell: (row) => decisionProtocols[row.protocol] ?? row.protocol,
          },
          {
            id: 'questions',
            header: t('Limit question types'),
            cell: (row) =>
              row.question_types
                ?.map((kind) => (kind === 'none' ? t('None') : kind))
                .join(' · ') || fallback,
          },
          {
            id: 'media',
            header: t('Limit media'),
            cell: (row) =>
              row.media?.map((kind) => mediaLabels[kind] ?? kind).join(' · ') ||
              fallback,
          },
          {
            id: 'max_questions',
            header: t('Max questions'),
            cell: (row) => row.max_questions || fallback,
          },
          {
            id: 'max_images',
            header: t('Max images'),
            cell: (row) => row.max_images || fallback,
          },
          {
            id: 'context',
            header: t('Context length'),
            cell: (row) => row.context || fallback,
          },
        ]}
      />
    </section>
  )
}

export function ModelConnections(props: { model: Model }) {
  const { t } = useTranslation()
  return (
    <div className='min-h-0 flex-1 space-y-6 overflow-auto p-4'>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Channel availability and group access are derived from enabled channels. Importing metadata does not create a callable channel.'
        )}
      </p>
      <ModelSquareStatus model={props.model} detail />
      <section className='space-y-3'>
        <h3 className='font-medium'>{t('Bound Channels')}</h3>
        {props.model.bound_channels?.length ? (
          <StaticDataTable
            data={props.model.bound_channels}
            columns={[
              {
                id: 'name',
                header: t('Channel'),
                cell: (channel) => channel.name,
              },
              {
                id: 'type',
                header: t('Type'),
                cell: (channel) => channel.type,
              },
            ]}
          />
        ) : (
          <EmptyState title={t('No available channels')} />
        )}
      </section>
      <DecisionConnections model={props.model} />
      <section className='space-y-3'>
        <h3 className='font-medium'>{t('Enable Groups')}</h3>
        <div className='flex flex-wrap gap-2'>
          {props.model.enable_groups?.map((group) => (
            <GroupBadge key={group} group={group} />
          ))}
          {!props.model.enable_groups?.length && (
            <span className='text-muted-foreground text-sm'>
              {t('No enabled groups')}
            </span>
          )}
        </div>
      </section>
      <section className='space-y-3'>
        <h3 className='font-medium'>{t('Supported endpoints')}</h3>
        <div className='flex flex-wrap gap-2'>
          {props.model.supported_endpoints?.map((endpoint) => (
            <StatusBadge
              key={endpoint}
              variant='neutral'
              label={
                Object.entries(decisionProtocols).find(
                  ([protocol]) => protocol === endpoint
                )?.[1] ?? endpoint
              }
            />
          ))}
          {!props.model.supported_endpoints?.length && (
            <span className='text-muted-foreground text-sm'>
              {t('No endpoints inferred from channels')}
            </span>
          )}
        </div>
      </section>
      {props.model.name_rule !== 0 && (
        <section className='space-y-3'>
          <h3 className='font-medium'>{t('Matched models')}</h3>
          <div className='flex flex-wrap gap-2'>
            {props.model.matched_models?.map((name) => (
              <StatusBadge key={name} variant='neutral' label={name} />
            ))}
          </div>
        </section>
      )}
    </div>
  )
}
