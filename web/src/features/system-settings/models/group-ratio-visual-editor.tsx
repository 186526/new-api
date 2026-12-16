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
import { useMemo, useState, memo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

import { safeJsonParse } from '../utils/json-parser'
import { AutoGroupOrderPanel } from './group-ratio/auto-group-order-panel'
import { GroupDetailSheet } from './group-ratio/group-detail-sheet'
import { GroupOverrideRules } from './group-ratio/group-override-rules'
import { GroupPricingTable } from './group-ratio/group-pricing-table'
import type {
  GroupSettingsSection,
  RegistryEntry,
} from './group-ratio/group-ratio-types'
import {
  normalizeRatio,
  parseRatioMap,
  parseUsableMap,
} from './group-ratio/ratio-json'
import { GroupSpecialUsableRulesEditor } from './group-special-usable-editor'

export type { GroupSettingsSection } from './group-ratio/group-ratio-types'

type GroupRatioVisualEditorProps = {
  section: GroupSettingsSection
  onSectionChange: (section: GroupSettingsSection) => void
  defaultUseAutoGroupField: ReactNode
  groupRatio: string
  topupGroupRatio: string
  userUsableGroups: string
  groupGroupRatio: string
  autoGroups: string
  maxTokenAutoGroupsField: ReactNode
  groupSpecialUsableGroup: string
  onChange: (field: string, value: string) => void
}

export const GroupRatioVisualEditor = memo(function GroupRatioVisualEditor(
  props: GroupRatioVisualEditorProps
) {
  const { t } = useTranslation()
  const [detailGroup, setDetailGroup] = useState<string | null>(null)

  const registry = useMemo<RegistryEntry[]>(() => {
    const ratioMap = parseRatioMap(props.groupRatio)
    const usableMap = parseUsableMap(props.userUsableGroups)
    const topupMap = parseRatioMap(props.topupGroupRatio)
    const names = new Set([
      ...Object.keys(ratioMap),
      ...Object.keys(usableMap),
      ...Object.keys(topupMap),
    ])
    return [...names].map((name) => ({
      name,
      ratio: normalizeRatio(ratioMap[name]),
    }))
  }, [props.groupRatio, props.userUsableGroups, props.topupGroupRatio])

  const registryNames = useMemo(
    () => registry.map((entry) => entry.name),
    [registry]
  )

  const autoGroupsList = useMemo(() => {
    return safeJsonParse<string[]>(props.autoGroups, {
      fallback: [],
      context: 'auto groups',
    })
  }, [props.autoGroups])

  return (
    <Tabs
      value={props.section}
      onValueChange={(value) =>
        props.onSectionChange(value as GroupSettingsSection)
      }
      className='min-w-0 gap-5'
    >
      <div className='min-w-0 overflow-x-auto pb-1'>
        <TabsList aria-label={t('Group settings')} className='w-full min-w-max'>
          <TabsTrigger value='pricing' className='px-3'>
            {t('Pricing groups')}
          </TabsTrigger>
          <TabsTrigger value='overrides' className='px-3'>
            {t('Special ratio rules')}
          </TabsTrigger>
          <TabsTrigger value='visibility' className='px-3'>
            {t('Group visibility')}
          </TabsTrigger>
          <TabsTrigger value='auto' className='px-3'>
            {t('Auto group order')}
          </TabsTrigger>
        </TabsList>
      </div>
      <TabsContent value='pricing' keepMounted>
        <GroupPricingTable
          groupRatio={props.groupRatio}
          userUsableGroups={props.userUsableGroups}
          topupGroupRatio={props.topupGroupRatio}
          onChange={props.onChange}
          onShowDetail={setDetailGroup}
        />
      </TabsContent>
      <TabsContent value='overrides' keepMounted>
        <GroupOverrideRules
          registry={registry}
          groupGroupRatio={props.groupGroupRatio}
          onChange={props.onChange}
        />
      </TabsContent>
      <TabsContent value='visibility' keepMounted>
        <GroupSpecialUsableRulesEditor
          value={props.groupSpecialUsableGroup}
          groupOptions={registryNames}
          onChange={(value) => props.onChange('GroupSpecialUsableGroup', value)}
        />
      </TabsContent>
      <TabsContent value='auto' keepMounted>
        <AutoGroupOrderPanel
          autoGroupsList={autoGroupsList}
          registryNames={registryNames}
          defaultUseAutoGroupField={props.defaultUseAutoGroupField}
          maxTokenAutoGroupsField={props.maxTokenAutoGroupsField}
          onChange={props.onChange}
        />
      </TabsContent>

      <GroupDetailSheet
        groupName={detailGroup}
        onOpenChange={(open) => {
          if (!open) setDetailGroup(null)
        }}
        registry={registry}
        topupGroupRatio={props.topupGroupRatio}
        userUsableGroups={props.userUsableGroups}
        groupGroupRatio={props.groupGroupRatio}
        autoGroups={autoGroupsList}
        groupSpecialUsableGroup={props.groupSpecialUsableGroup}
      />
    </Tabs>
  )
})
