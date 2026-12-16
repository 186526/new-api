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
import { ChevronDown, ChevronRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Combobox } from '@/components/ui/combobox'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { TabsContent } from '@/components/ui/tabs'

import {
  ADVANCED_CUSTOM_TEMPLATE_OPTIONS,
  getAdvancedCustomIncomingPathLabel,
} from '../../../lib/advanced-custom'
import { RouteGroupEditor } from './route-group-editor'
import { RouteModeBadges } from './route-mode-badges'
import type { AdvancedCustomRouteGroup } from './types'
import type { AdvancedCustomEditor } from './use-advanced-custom-editor'

export function ForwardingRoutesTab(props: { editor: AdvancedCustomEditor }) {
  const { t } = useTranslation()
  const editor = props.editor

  const toggleGroup = (
    routeGroup: AdvancedCustomRouteGroup,
    expanded: boolean
  ) => {
    editor.setExpandedRouteGroups((current) => {
      const next = new Set(current)
      if (expanded) next.add(routeGroup.incomingPath)
      else next.delete(routeGroup.incomingPath)
      return next
    })
  }

  return (
    <TabsContent value='forwarding' className='flex flex-col gap-4 p-4'>
      <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
        <div>
          <p className='font-medium'>{t('Forwarding Routes')}</p>
          <p className='text-muted-foreground text-xs'>
            {t('Add routes individually or replace them from a template.')}
          </p>
        </div>
        <div className='flex flex-wrap gap-2'>
          <Combobox
            options={editor.availableIncomingPathOptions}
            value=''
            onValueChange={(incomingPath) => {
              if (typeof incomingPath === 'string') {
                editor.addRoute(incomingPath)
              }
            }}
            disabled={editor.availableIncomingPathOptions.length === 0}
            className='w-full'
            placeholder={t('Add route')}
          />
          <Select
            value={null}
            onValueChange={(value) => {
              if (typeof value === 'string') editor.selectTemplate(value)
            }}
          >
            <SelectTrigger size='sm'>
              <SelectValue placeholder={t('Add template')} />
            </SelectTrigger>
            <SelectContent align='end' alignItemWithTrigger={false}>
              <SelectGroup>
                {ADVANCED_CUSTOM_TEMPLATE_OPTIONS.map((template) => (
                  <SelectItem key={template.value} value={template.value}>
                    {t(template.label)}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => editor.setExpandedRouteGroups(new Set())}
          >
            {t('Collapse all')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() =>
              editor.setExpandedRouteGroups(
                new Set(editor.routeGroups.map((group) => group.incomingPath))
              )
            }
          >
            {t('Expand all')}
          </Button>
        </div>
      </div>

      {editor.validationError ? (
        <Alert variant='destructive'>
          <AlertDescription className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
            <span>
              {editor.validationError.routeIndex !== undefined
                ? `${t('Route')} ${editor.validationError.routeIndex + 1}: `
                : ''}
              {t(editor.validationError.message)}
            </span>
            {editor.canFixCatchAllOrder ? (
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={editor.fixCatchAllOrder}
              >
                {t('Fix order')}
              </Button>
            ) : null}
          </AlertDescription>
        </Alert>
      ) : null}

      <div className='flex flex-col gap-3'>
        {editor.routeGroups.map((routeGroup) => (
          <Collapsible
            key={routeGroup.incomingPath || 'advanced-custom-empty-path'}
            open={editor.expandedRouteGroups.has(routeGroup.incomingPath)}
            onOpenChange={(expanded) => toggleGroup(routeGroup, expanded)}
            className='rounded-md border'
          >
            <CollapsibleTrigger
              render={
                <button
                  type='button'
                  className='hover:bg-muted/50 focus-visible:ring-ring/50 flex min-h-11 w-full items-center gap-3 rounded-md px-3 py-2 text-left outline-none focus-visible:ring-3'
                />
              }
            >
              {editor.expandedRouteGroups.has(routeGroup.incomingPath) ? (
                <ChevronDown className='size-4 shrink-0' aria-hidden='true' />
              ) : (
                <ChevronRight className='size-4 shrink-0' aria-hidden='true' />
              )}
              <span className='min-w-0 flex-1'>
                <span className='flex min-w-0 flex-wrap items-center gap-2'>
                  <span className='truncate font-medium'>
                    {getAdvancedCustomIncomingPathLabel(
                      routeGroup.incomingPath
                    )}
                  </span>
                  <RouteModeBadges
                    routes={routeGroup.routeRows.map(
                      (routeRow) => routeRow.route
                    )}
                  />
                </span>
                <span className='text-muted-foreground block truncate font-mono text-xs'>
                  {routeGroup.incomingPath}
                </span>
              </span>
              <Badge variant='outline'>
                {routeGroup.routeRows.length} {t('Routes')}
              </Badge>
            </CollapsibleTrigger>
            <CollapsibleContent className='border-t'>
              <RouteGroupEditor
                group={routeGroup}
                usedIncomingPaths={editor.usedIncomingPaths}
                validationError={editor.validationError}
                hideHeader
                onAddRoute={() =>
                  editor.addRouteForIncomingPath(routeGroup.incomingPath)
                }
                onIncomingPathChange={(nextIncomingPath) =>
                  editor.updateGroupIncomingPath(routeGroup, nextIncomingPath)
                }
                onMoveRoute={(index, direction) =>
                  editor.moveRouteWithinGroup(index, direction)
                }
                onMoveRouteToEnd={editor.moveRouteToGroupEnd}
                onRemoveRoute={editor.removeRoute}
                onRouteChange={editor.updateRoute}
              />
            </CollapsibleContent>
          </Collapsible>
        ))}
      </div>
    </TabsContent>
  )
}
