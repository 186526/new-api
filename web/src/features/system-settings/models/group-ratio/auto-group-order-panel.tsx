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
import { Reorder } from 'motion/react'
import { useCallback, useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { AutoGroupOrderItem } from '@/components/auto-group-order-item'
import { EmptyState } from '@/components/empty-state'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Separator } from '@/components/ui/separator'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { GroupNameSelect } from './group-name-select'
import { sectionCardClassName, sectionHeaderClassName } from './panel-styles'
import { UnknownGroupBadge } from './unknown-group-badge'

type AutoGroupOrderPanelProps = {
  autoGroupsList: string[]
  registryNames: string[]
  defaultUseAutoGroupField: ReactNode
  maxTokenAutoGroupsField: ReactNode
  onChange: (field: string, value: string) => void
}

export function AutoGroupOrderPanel(props: AutoGroupOrderPanelProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const autoGroupsList = props.autoGroupsList
  const onChange = props.onChange

  const handleAutoGroupAdd = useCallback(
    (name: string) => {
      if (autoGroupsList.includes(name)) return
      onChange('AutoGroups', JSON.stringify([...autoGroupsList, name], null, 2))
    },
    [autoGroupsList, onChange]
  )

  const handleAutoGroupDelete = useCallback(
    (index: number) => {
      const list = autoGroupsList.filter((_, i) => i !== index)
      onChange('AutoGroups', JSON.stringify(list, null, 2))
    },
    [autoGroupsList, onChange]
  )

  const handleAutoGroupMove = useCallback(
    (index: number, direction: 'up' | 'down') => {
      const list = [...autoGroupsList]
      const newIndex = direction === 'up' ? index - 1 : index + 1
      if (newIndex < 0 || newIndex >= list.length) return
      ;[list[index], list[newIndex]] = [list[newIndex], list[index]]
      onChange('AutoGroups', JSON.stringify(list, null, 2))
    },
    [autoGroupsList, onChange]
  )

  const autoGroupCandidates = useMemo(
    () => props.registryNames.filter((name) => !autoGroupsList.includes(name)),
    [props.registryNames, autoGroupsList]
  )

  return (
    <Card className={sectionCardClassName}>
      <CardHeader className={sectionHeaderClassName}>
        <CardTitle>{t('Auto group order')}</CardTitle>
        <CardDescription>
          {t(
            'Priority order for tokens in the auto group. The system tries groups from top to bottom.'
          )}
        </CardDescription>
      </CardHeader>
      <CardContent className='grid gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(16rem,0.7fr)]'>
        <div className='flex min-w-0 flex-col gap-3'>
          <GroupNameSelect
            options={autoGroupCandidates}
            value={null}
            className='w-full'
            placeholder={t('Add group')}
            onValueChange={handleAutoGroupAdd}
          />
          {autoGroupsList.length === 0 ? (
            <EmptyState
              className='min-h-40'
              title={t('No auto groups configured')}
              description={t('Add groups in the order they should be tried.')}
            />
          ) : (
            <Reorder.Group
              as='ol'
              axis='y'
              values={autoGroupsList}
              onReorder={(groups) =>
                onChange('AutoGroups', JSON.stringify(groups, null, 2))
              }
              aria-label={t('Auto group order')}
              className='flex flex-col gap-2'
            >
              {autoGroupsList.map((group, index) => (
                <AutoGroupOrderItem
                  key={group}
                  group={group}
                  index={index}
                  count={autoGroupsList.length}
                  onMove={handleAutoGroupMove}
                  onRemove={() => handleAutoGroupDelete(index)}
                  leading={
                    <span className='text-muted-foreground w-5 shrink-0 text-center text-sm tabular-nums'>
                      {formatNumber(index + 1, locale)}
                    </span>
                  }
                >
                  {!props.registryNames.includes(group) && (
                    <UnknownGroupBadge />
                  )}
                </AutoGroupOrderItem>
              ))}
            </Reorder.Group>
          )}
        </div>
        <div className='bg-muted/20 flex min-w-0 flex-col gap-4 self-start rounded-lg border p-4'>
          {props.defaultUseAutoGroupField}
          <Separator />
          {props.maxTokenAutoGroupsField}
        </div>
      </CardContent>
    </Card>
  )
}
