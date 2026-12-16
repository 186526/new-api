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
import { Plus } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { cn } from '@/lib/utils'

import {
  ADVANCED_CUSTOM_INCOMING_PATH_OPTIONS,
  ADVANCED_CUSTOM_MODEL_LIST_LABEL,
  ADVANCED_CUSTOM_MODEL_LIST_PATH,
  type AdvancedCustomValidationError,
} from '../../../lib/advanced-custom'
import type { AdvancedCustomRoute } from '../../../types'
import { routeEditorGridClassName } from './constants'
import { ModelRuleHelpPopover, PassThroughHelpPopover } from './help-popovers'
import { isCatchAllRoute } from './route-helpers'
import { RouteEditor } from './route-editor'
import type { AdvancedCustomRouteGroup } from './types'

type RouteGroupEditorProps = {
  group: AdvancedCustomRouteGroup
  usedIncomingPaths: ReadonlySet<string>
  validationError: AdvancedCustomValidationError | null
  hideHeader?: boolean
  onAddRoute: () => void
  onIncomingPathChange: (incomingPath: string | null) => void
  onMoveRoute: (index: number, direction: -1 | 1) => void
  onMoveRouteToEnd: (index: number) => void
  onRemoveRoute: (index: number) => void
  onRouteChange: (index: number, patch: Partial<AdvancedCustomRoute>) => void
}

export function RouteGroupEditor(props: RouteGroupEditorProps) {
  const { t } = useTranslation()
  const incomingPath = props.group.incomingPath || '/v1/chat/completions'
  const isModelListGroup = incomingPath === ADVANCED_CUSTOM_MODEL_LIST_PATH
  const catchAllRoute = props.group.routeRows.find((routeRow) =>
    isCatchAllRoute(routeRow.route)
  )
  const catchAllRoutePosition = catchAllRoute
    ? props.group.routeRows.findIndex(
        (routeRow) => routeRow.index === catchAllRoute.index
      )
    : -1
  const hasCatchAll = catchAllRoute !== undefined
  const catchAllIsLast =
    !hasCatchAll || catchAllRoutePosition === props.group.routeRows.length - 1
  const groupHasError =
    props.validationError?.routeIndex !== undefined &&
    props.group.routeRows.some(
      (routeRow) => routeRow.index === props.validationError?.routeIndex
    )

  return (
    <section
      className={cn(
        'border-border overflow-hidden rounded-md border',
        groupHasError && 'border-destructive/60'
      )}
    >
      {!props.hideHeader ? (
        <div className='bg-muted/20 flex flex-col gap-3 p-3 lg:flex-row lg:items-center lg:justify-between'>
          <div className='flex min-w-0 flex-1 flex-col gap-2'>
            <div className='flex flex-wrap items-center gap-2'>
              <span className='text-sm font-medium'>{t('Route group')}</span>
              <Badge variant='secondary'>
                {props.group.routeRows.length} {t('Routes')}
              </Badge>
              {isModelListGroup ? (
                <Badge variant='outline'>
                  {ADVANCED_CUSTOM_MODEL_LIST_LABEL}
                </Badge>
              ) : (
                <Badge variant={hasCatchAll ? 'outline' : 'secondary'}>
                  {hasCatchAll ? t('Fallback route') : t('Model-scoped only')}
                </Badge>
              )}
              {!isModelListGroup && !catchAllIsLast ? (
                <Badge variant='destructive'>
                  {t('Fallback must be last')}
                </Badge>
              ) : null}
            </div>
            <Combobox
              options={ADVANCED_CUSTOM_INCOMING_PATH_OPTIONS.map((option) => ({
                ...option,
                description: option.value,
                disabled:
                  (option.value !== incomingPath &&
                    props.usedIncomingPaths.has(option.value)) ||
                  (option.value === ADVANCED_CUSTOM_MODEL_LIST_PATH &&
                    props.group.routeRows.length > 1),
              }))}
              value={incomingPath}
              onValueChange={props.onIncomingPathChange}
              className='h-9 max-w-full lg:max-w-[420px]'
            />
          </div>
        </div>
      ) : null}

      <div className={cn('px-3 py-2', !props.hideHeader && 'border-t')}>
        <div className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
          <p className='text-muted-foreground text-xs leading-relaxed'>
            {isModelListGroup
              ? t(
                  'This route discovers upstream OpenAI models and cannot be split or matched by client model rules.'
                )
              : t(
                  'Routes with the same incoming path are split by client model rules. Unmatched requests use the final fallback.'
                )}
          </p>
          {!isModelListGroup ? (
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={props.onAddRoute}
            >
              <Plus data-icon='inline-start' aria-hidden='true' />
              {t('Add split')}
            </Button>
          ) : null}
        </div>
        {groupHasError && props.validationError ? (
          <p className='text-destructive mt-1 text-xs'>
            {props.validationError.routeIndex !== undefined
              ? `${t('Route')} ${props.validationError.routeIndex + 1}: `
              : ''}
            {t(props.validationError.message)}
          </p>
        ) : null}
      </div>

      <div
        className={cn(
          'text-muted-foreground hidden items-center gap-2 border-t bg-muted/10 px-3 py-2 text-xs font-medium lg:grid',
          routeEditorGridClassName
        )}
      >
        <span>{t('Route')}</span>
        <span className='inline-flex items-center gap-1'>
          {t('Client model')}
          <ModelRuleHelpPopover />
        </span>
        <span>{t('Upstream path')}</span>
        <span>{t('Converter')}</span>
        <span>{t('Auth')}</span>
        <span className='inline-flex items-center gap-1'>
          {t('Pass-through')}
          <PassThroughHelpPopover />
        </span>
        <span className='text-right'>{t('Actions')}</span>
      </div>

      <div className='divide-y'>
        {props.group.routeRows.map((routeRow, position) => {
          const canMoveUp = position > 0
          const canMoveDown = position < props.group.routeRows.length - 1
          const catchAllOutOfOrder =
            isCatchAllRoute(routeRow.route) && canMoveDown
          const routeErrorMessage =
            props.validationError?.routeIndex === routeRow.index
              ? props.validationError.message
              : undefined

          return (
            <RouteEditor
              key={routeRow.routeKey}
              route={routeRow.route}
              index={routeRow.index}
              errorMessage={routeErrorMessage}
              canMoveUp={canMoveUp}
              canMoveDown={canMoveDown}
              catchAllOutOfOrder={catchAllOutOfOrder}
              onChange={(patch) => props.onRouteChange(routeRow.index, patch)}
              onMoveDown={() => props.onMoveRoute(routeRow.index, 1)}
              onMoveUp={() => props.onMoveRoute(routeRow.index, -1)}
              onMoveCatchAllToEnd={() =>
                props.onMoveRouteToEnd(routeRow.index)
              }
              onRemove={() => props.onRemoveRoute(routeRow.index)}
            />
          )
        })}
      </div>
    </section>
  )
}
