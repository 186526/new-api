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
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'

import type { ProviderSummary } from '../lib/admin'
import type { GroupPolicyFormValues, ToolContract } from '../lib/group-policies'
import { ProviderOrderEditor } from './ProviderOrderEditor'

export function CapabilityPolicyCard(props: {
  title: string
  description: string
  icon: React.ReactNode
  contract: ToolContract
  state: {
    mode: GroupPolicyFormValues['rules'][ToolContract]['mode']
    order: string
    mixed: boolean
  }
  disabled: boolean
  directory?: ProviderSummary[]
  onModeChange: (
    mode: GroupPolicyFormValues['rules'][ToolContract]['mode']
  ) => void
  onOrderChange: (order: string) => void
}) {
  const { t } = useTranslation()
  const titleId = useId()
  const modeHelpId = useId()

  function modeHelp(): string {
    if (props.state.mixed) {
      return t('toolsApi.mixedModeHelp', {
        defaultValue:
          'Protocols use different rules. See per-protocol overrides.',
      })
    }
    switch (props.state.mode) {
      case 'inherit':
        if (props.contract === 'tools/fetch') {
          return t('toolsApi.inheritFetchHelp', {
            defaultValue:
              'Uses configured global routing defaults. The built-in Fetch order ranks eligible channel providers first, then Local Fetch, then global Exa when its key is configured. Global provider order can change this ranking.',
          })
        }
        return t('toolsApi.inheritSearchHelp', {
          defaultValue: 'Uses configured global routing defaults for Search.',
        })
      case 'disabled':
        return t('toolsApi.disabledModeHelp', {
          defaultValue: 'Blocks requests to these endpoints for this group.',
        })
      case 'prefer':
        return t('toolsApi.preferModeHelp', {
          defaultValue:
            'Ranks listed eligible providers first. Unlisted eligible providers can still be used.',
        })
      case 'only':
        return t('toolsApi.onlyModeHelp', {
          defaultValue:
            'Uses only listed providers that are eligible. Listing a provider does not make it eligible.',
        })
    }
  }

  return (
    <div className='flex flex-col gap-3 rounded-lg border p-3.5'>
      <div className='flex items-start justify-between gap-2'>
        <div className='flex flex-col gap-0.5'>
          <h4
            id={titleId}
            className='flex items-center gap-1.5 text-sm font-medium'
          >
            {props.icon}
            {props.title}
          </h4>
          <p className='text-muted-foreground text-xs'>{props.description}</p>
        </div>
        {props.state.mixed && (
          <Badge variant='outline' className='shrink-0 text-[11px]'>
            {t('Mixed')}
          </Badge>
        )}
      </div>

      <div className='flex flex-col gap-1.5'>
        <ToggleGroup
          aria-labelledby={titleId}
          aria-describedby={modeHelpId}
          disabled={props.disabled}
          value={props.state.mixed ? [] : [props.state.mode]}
          onValueChange={(value) => {
            if (value[0]) {
              props.onModeChange(
                value[0] as GroupPolicyFormValues['rules'][ToolContract]['mode']
              )
            }
          }}
          variant='outline'
          className='flex flex-wrap'
        >
          <ToggleGroupItem value='inherit' className='h-8 text-xs'>
            {t('toolsApi.inherit')}
          </ToggleGroupItem>
          <ToggleGroupItem value='disabled' className='h-8 text-xs'>
            {t('Disabled')}
          </ToggleGroupItem>
          <ToggleGroupItem value='prefer' className='h-8 text-xs'>
            {t('toolsApi.prefer')}
          </ToggleGroupItem>
          <ToggleGroupItem value='only' className='h-8 text-xs'>
            {t('Only listed providers')}
          </ToggleGroupItem>
        </ToggleGroup>
        <p
          id={modeHelpId}
          role='status'
          className='text-muted-foreground text-xs'
        >
          {modeHelp()}
        </p>
      </div>

      {!props.state.mixed &&
        (props.state.mode === 'prefer' || props.state.mode === 'only') && (
          <ProviderOrderEditor
            value={props.state.order}
            onChange={props.onOrderChange}
            contract={props.contract}
            directory={props.directory}
            disabled={props.disabled}
          />
        )}
    </div>
  )
}
