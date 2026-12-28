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
import { Settings } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { RouteSimulator } from '@/features/tools-api/components/RouteSimulator'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
} from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'

import { CHANNEL_TYPE_ADVANCED_CUSTOM } from '../../lib'
import {
  isToolModel,
  getChannelToolAvailability,
} from '../../lib/websearch-setting'
import { CustomToolsControl } from '../dialogs/custom-tools-dialog'
import { WebSearchSetting } from '../websearch-setting'
import { CardHeading } from './channel-field-headings'
import { channelConfigurationBlockClassName } from './channel-field-styles'
import type { ChannelEditor } from './use-channel-editor'

export function ChannelToolFields({ editor }: { editor: ChannelEditor }) {
  const { t } = useTranslation()

  const {
    open,
    currentRow,
    currentUser,
    canEditSensitive,
    channelId,
    sensitiveLocked,
    currentGroups,
    currentType,
    currentBaseUrl,
    configuration,
    toolCatalog,
    toolCatalogFailed,
    channelData,
    groupsData,
  } = editor.draft
  const { isSubmitting } = editor.submission
  const { currentModelsArray } = editor.modelOptions

  const websearchSettingsBlock =
    getChannelToolAvailability(currentType, toolCatalog).canConfigure ||
    currentModelsArray.some(isToolModel) ? (
      <div
        role='group'
        aria-label={t('Search and fetch')}
        className={channelConfigurationBlockClassName(
          configuration.blocks.websearchSettings,
          'space-y-4'
        )}
      >
        <CardHeading
          status={configuration.blocks.websearchSettings}
          title={t('Search and fetch')}
          icon={<Settings className='size-4' />}
        />
        {toolCatalogFailed && !toolCatalog && (
          <p role='status' className='text-muted-foreground text-xs'>
            {t('Channel tool capabilities are unavailable.')}
          </p>
        )}
        <WebSearchSetting
          channelType={currentType}
          toolCatalog={toolCatalog}
          disabled={isSubmitting}
          settingsLocked={sensitiveLocked}
        />
        {open && currentType === CHANNEL_TYPE_ADVANCED_CUSTOM && (
          <CustomToolsControl
            key={channelId ?? 'new'}
            channelId={channelId}
            ready={
              channelData?.data?.type === CHANNEL_TYPE_ADVANCED_CUSTOM &&
              (channelData.data.base_url ?? '').trim() ===
                (currentBaseUrl ?? '').trim()
            }
            disabled={isSubmitting}
            canConfigure={canEditSensitive}
            canVerify={hasPermission(
              currentUser,
              ADMIN_PERMISSION_RESOURCES.CHANNEL,
              ADMIN_PERMISSION_ACTIONS.WRITE
            )}
          />
        )}
        {currentUser?.role === ROLE.SUPER_ADMIN && !!currentRow?.id && (
          <RouteSimulator
            groups={[
              ...new Set([
                ...(groupsData?.data ?? []),
                ...(currentGroups ?? []),
              ]),
            ]}
            selectedGroup={
              currentGroups?.[0] || groupsData?.data?.[0] || 'default'
            }
            fixedChannelId={currentRow.id}
          />
        )}
      </div>
    ) : null
  return websearchSettingsBlock
}
