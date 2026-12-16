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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { cn } from '@/lib/utils'

import {
  ADVANCED_CUSTOM_AUTH_MODE_OPTIONS,
  ADVANCED_CUSTOM_CONVERTER_OPTIONS,
  ADVANCED_CUSTOM_MODEL_LIST_LABEL,
  ADVANCED_CUSTOM_MODEL_LIST_PATH,
  type AdvancedCustomAuthMode,
  buildAdvancedCustomAuth,
  getAdvancedCustomAuthMode,
  getAdvancedCustomConverterDefaults,
  getAdvancedCustomConverterOptions,
  getAdvancedCustomUpstreamPathPlaceholder,
  getDefaultAdvancedCustomIncomingPath,
  isAdvancedCustomIncomingPathAllowed,
  isAdvancedCustomPassThroughAllowed,
  parseAdvancedCustomRouteModels,
} from '../../../lib/advanced-custom'
import type {
  AdvancedCustomConverter,
  AdvancedCustomRoute,
} from '../../../types'
import {
  longSelectContentClass,
  longSelectItemClass,
  passThroughDescriptionKey,
  routeEditorGridClassName,
  upstreamPathDescriptionKey,
} from './constants'
import { FieldBlock } from './field-block'
import { PassThroughHelpPopover } from './help-popovers'
import { RouteAuthFields } from './route-auth-fields'
import { getOptionLabel } from './route-helpers'
import { RouteModeBadges } from './route-mode-badges'
import { RouteModelsField } from './route-models-field'
import { RouteMoveActions } from './route-move-actions'

type RouteEditorProps = {
  route: AdvancedCustomRoute
  index: number
  errorMessage?: string
  canMoveUp: boolean
  canMoveDown: boolean
  catchAllOutOfOrder: boolean
  onChange: (patch: Partial<AdvancedCustomRoute>) => void
  onMoveUp: () => void
  onMoveDown: () => void
  onMoveCatchAllToEnd: () => void
  onRemove: () => void
}

export function RouteEditor(props: RouteEditorProps) {
  const { t } = useTranslation()
  const route = props.route
  const converter = route.converter || 'none'
  const authMode = getAdvancedCustomAuthMode(route)
  const incomingPath =
    route.incoming_path || getDefaultAdvancedCustomIncomingPath(converter)
  const isModelListRoute = incomingPath === ADVANCED_CUSTOM_MODEL_LIST_PATH
  const converterOptions = useMemo(
    () => getAdvancedCustomConverterOptions(incomingPath),
    [incomingPath]
  )
  const converterTriggerLabel =
    ADVANCED_CUSTOM_CONVERTER_OPTIONS.find(
      (option) => option.value === converter
    )?.triggerLabel || converter
  const authLabel = getOptionLabel(ADVANCED_CUSTOM_AUTH_MODE_OPTIONS, authMode)
  const isFallback =
    !isModelListRoute &&
    parseAdvancedCustomRouteModels(route.models?.join(', ') || '').length === 0
  const passThroughAllowed =
    !isModelListRoute && isAdvancedCustomPassThroughAllowed(converter)
  const passThroughEnabled =
    passThroughAllowed && route.pass_through_body_enabled === true

  const setConverter = (nextConverter: AdvancedCustomConverter) => {
    let nextIncomingPath = incomingPath
    if (!isAdvancedCustomIncomingPathAllowed(nextIncomingPath, nextConverter)) {
      nextIncomingPath = getDefaultAdvancedCustomIncomingPath(nextConverter)
    }
    const defaults = getAdvancedCustomConverterDefaults(
      nextConverter,
      nextIncomingPath
    )
    props.onChange({
      converter: nextConverter,
      incoming_path: nextIncomingPath,
      upstream_path: defaults.upstream_path,
      auth: defaults.auth,
      pass_through_body_enabled: isAdvancedCustomPassThroughAllowed(
        nextConverter
      )
        ? route.pass_through_body_enabled
        : false,
    })
  }

  const setAuthMode = (mode: AdvancedCustomAuthMode) => {
    props.onChange({ auth: buildAdvancedCustomAuth(mode, route.auth) })
  }

  return (
    <div
      className={cn(
        'flex flex-col gap-4 px-4 py-4 lg:gap-2 lg:px-3 lg:py-3',
        props.errorMessage && 'bg-destructive/5'
      )}
    >
      <div
        className={cn(
          'grid gap-4 md:grid-cols-2 lg:items-center lg:gap-2',
          routeEditorGridClassName
        )}
      >
        <div className='flex min-w-0 items-start justify-between gap-3 md:col-span-2 lg:col-span-1'>
          <div className='min-w-0 space-y-2'>
            <div className='flex min-w-0 flex-wrap items-center gap-2'>
              <div className='text-sm font-medium'>
                {t('Route')} {props.index + 1}
              </div>
              {isModelListRoute ? (
                <Badge variant='outline'>
                  {ADVANCED_CUSTOM_MODEL_LIST_LABEL}
                </Badge>
              ) : null}
              {!isModelListRoute && isFallback ? (
                <Badge variant='outline'>{t('Fallback')}</Badge>
              ) : null}
              <RouteModeBadges routes={[route]} />
            </div>
          </div>
          <div className='flex shrink-0 items-center gap-1 lg:hidden'>
            <RouteMoveActions
              canMoveUp={props.canMoveUp}
              canMoveDown={props.canMoveDown}
              catchAllOutOfOrder={props.catchAllOutOfOrder}
              onMoveUp={props.onMoveUp}
              onMoveDown={props.onMoveDown}
              onMoveCatchAllToEnd={props.onMoveCatchAllToEnd}
              onRemove={props.onRemove}
            />
          </div>
        </div>

        <RouteModelsField
          route={route}
          errorMessage={props.errorMessage}
          onChange={props.onChange}
        />

        <FieldBlock
          label={t('Upstream path')}
          className='lg:gap-1'
          labelClassName='lg:sr-only'
        >
          <Input
            value={route.upstream_path || ''}
            onChange={(event) =>
              props.onChange({
                upstream_path: event.target.value,
              })
            }
            placeholder={getAdvancedCustomUpstreamPathPlaceholder(
              converter,
              incomingPath
            )}
          />
          <p className='text-muted-foreground text-xs leading-relaxed lg:hidden'>
            {t(upstreamPathDescriptionKey)}
          </p>
        </FieldBlock>

        <FieldBlock
          label={t('Converter')}
          className='lg:gap-1'
          labelClassName='lg:sr-only'
        >
          <Select
            value={converter}
            disabled={isModelListRoute && converter === 'none'}
            onValueChange={(value) =>
              setConverter(value as AdvancedCustomConverter)
            }
          >
            <SelectTrigger className='w-full max-w-full lg:h-8'>
              <SelectValue className='min-w-0 truncate'>
                {t(converterTriggerLabel)}
              </SelectValue>
            </SelectTrigger>
            <SelectContent
              alignItemWithTrigger={false}
              className={longSelectContentClass}
            >
              <SelectGroup>
                {converterOptions.map((option) => (
                  <SelectItem
                    key={option.value}
                    value={option.value}
                    className={longSelectItemClass}
                  >
                    <span className='min-w-0 leading-snug break-words whitespace-normal'>
                      {t(option.label)}
                    </span>
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </FieldBlock>

        <FieldBlock
          label={t('Auth')}
          className='lg:gap-1'
          labelClassName='lg:sr-only'
        >
          <Select
            value={authMode}
            onValueChange={(value) =>
              setAuthMode(value as AdvancedCustomAuthMode)
            }
          >
            <SelectTrigger className='w-full max-w-full lg:h-8'>
              <SelectValue className='min-w-0 truncate'>
                {t(authLabel)}
              </SelectValue>
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                {ADVANCED_CUSTOM_AUTH_MODE_OPTIONS.map((option) => (
                  <SelectItem key={option.value} value={option.value}>
                    {t(option.label)}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        </FieldBlock>

        <FieldBlock
          label={
            <span className='inline-flex items-center gap-1'>
              {t('Pass-through')}
              <PassThroughHelpPopover />
            </span>
          }
          className='lg:gap-1'
          labelClassName='lg:sr-only'
        >
          <div className='flex h-9 items-center lg:h-8'>
            <Switch
              checked={passThroughEnabled}
              disabled={!passThroughAllowed}
              aria-label={t('Pass-through')}
              onCheckedChange={(checked) =>
                props.onChange({ pass_through_body_enabled: checked })
              }
            />
          </div>
          <p className='text-muted-foreground text-xs leading-relaxed lg:hidden'>
            {t(passThroughDescriptionKey)}
          </p>
        </FieldBlock>

        <div className='hidden items-center justify-end gap-1 lg:flex'>
          <RouteMoveActions
            canMoveUp={props.canMoveUp}
            canMoveDown={props.canMoveDown}
            catchAllOutOfOrder={props.catchAllOutOfOrder}
            onMoveUp={props.onMoveUp}
            onMoveDown={props.onMoveDown}
            onMoveCatchAllToEnd={props.onMoveCatchAllToEnd}
            onRemove={props.onRemove}
          />
        </div>
      </div>

      {props.errorMessage ? (
        <p className='text-destructive text-xs'>{t(props.errorMessage)}</p>
      ) : null}

      {authMode === 'header' || authMode === 'query' ? (
        <RouteAuthFields
          route={route}
          authMode={authMode}
          onChange={props.onChange}
        />
      ) : null}
    </div>
  )
}
