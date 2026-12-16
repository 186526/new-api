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

import { Badge } from '@/components/ui/badge'
import { Input } from '@/components/ui/input'

import {
  ADVANCED_CUSTOM_MODEL_LIST_LABEL,
  ADVANCED_CUSTOM_MODEL_LIST_PATH,
  getAdvancedCustomModelRuleKind,
  getAdvancedCustomRegexModelPattern,
  getDefaultAdvancedCustomIncomingPath,
  parseAdvancedCustomRouteModels,
} from '../../../lib/advanced-custom'
import type { AdvancedCustomRoute } from '../../../types'
import { FieldBlock } from './field-block'
import { ModelRuleHelpPopover } from './help-popovers'

type RouteModelsFieldProps = {
  route: AdvancedCustomRoute
  errorMessage?: string
  onChange: (patch: Partial<AdvancedCustomRoute>) => void
}

export function RouteModelsField(props: RouteModelsFieldProps) {
  const { t } = useTranslation()
  const route = props.route
  const converter = route.converter || 'none'
  const incomingPath =
    route.incoming_path || getDefaultAdvancedCustomIncomingPath(converter)
  const isModelListRoute = incomingPath === ADVANCED_CUSTOM_MODEL_LIST_PATH
  const modelsInputValue = route.models?.join(', ') || ''
  const parsedRouteModels = parseAdvancedCustomRouteModels(modelsInputValue)
  const isFallback = !isModelListRoute && parsedRouteModels.length === 0

  const setModelsInput = (value: string) => {
    props.onChange({
      models: value === '' ? [] : value.split(','),
    })
  }

  const normalizeModelsInput = (value: string) => {
    props.onChange({ models: parseAdvancedCustomRouteModels(value) })
  }

  return (
    <FieldBlock
      label={
        <span className='inline-flex items-center gap-1'>
          {t('Client model')}
          <ModelRuleHelpPopover />
        </span>
      }
      className='lg:gap-1'
      labelClassName='lg:sr-only'
    >
      {isModelListRoute && parsedRouteModels.length === 0 ? (
        <div className='flex h-9 items-center'>
          <Badge variant='outline'>{ADVANCED_CUSTOM_MODEL_LIST_LABEL}</Badge>
        </div>
      ) : (
        <>
          <Input
            value={modelsInputValue}
            onChange={(event) => setModelsInput(event.target.value)}
            onBlur={(event) => normalizeModelsInput(event.target.value)}
            placeholder={
              isFallback
                ? t('Leave empty for fallback')
                : t('e.g. gpt-4o, gemini-2.5-flash')
            }
            aria-invalid={Boolean(props.errorMessage)}
          />
          <div className='flex flex-wrap gap-1'>
            {isFallback ? (
              <Badge variant='outline'>{t('Fallback')}</Badge>
            ) : (
              parsedRouteModels.map((model) => {
                const ruleKind = getAdvancedCustomModelRuleKind(model)
                const displayModel =
                  ruleKind === 'regex'
                    ? getAdvancedCustomRegexModelPattern(model) || model
                    : model
                return (
                  <Badge
                    key={model}
                    variant={ruleKind === 'regex' ? 'outline' : 'secondary'}
                    className='max-w-full gap-1.5 font-mono'
                  >
                    <span className='font-sans text-[10px] font-semibold tracking-normal uppercase'>
                      {t(ruleKind === 'regex' ? 'Regex' : 'Exact')}
                    </span>
                    <span className='truncate'>{displayModel}</span>
                  </Badge>
                )
              })
            )}
          </div>
        </>
      )}
    </FieldBlock>
  )
}
