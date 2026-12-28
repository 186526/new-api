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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { ChannelQuickOptions } from '../channel-quick-options'
import { ChannelConfiguration } from './channel-configuration'
import { ChannelConnectionFields } from './channel-connection-fields'
import { ChannelModelFields } from './channel-model-fields'
import { ChannelRequestFields } from './channel-request-fields'
import { ChannelRoutingFields } from './channel-routing-fields'
import { ChannelTransportFields } from './channel-transport-fields'
import { ChannelEditorLoadingState } from './sections'
import type { ChannelEditor } from './use-channel-editor'

export function ChannelDrawerForm({ editor }: { editor: ChannelEditor }) {
  const { t } = useTranslation()

  const {
    isEditing,
    sensitiveLocked,
    providerTarget,
    configurationSection,
    setConfigurationSection,
    viewportWide,
    currentType,
    configuration,
    channelData,
    isChannelError,
    channelError,
    refetchChannel,
  } = editor.draft
  const { isChannelDetailLoading } = editor.provider
  const { confirmEnablePassthrough, isSubmitting } = editor.submission
  const { mappingCount } = editor.modelOptions

  let formContent: ReactNode
  if (!isEditing && !providerTarget) {
    formContent = null
  } else if (isEditing && isChannelError && !channelData?.data) {
    formContent = (
      <ErrorState
        title={t('Failed to load channel')}
        description={getServerErrorMessage(
          channelError,
          t('Failed to load channel')
        )}
        onRetry={() => {
          void refetchChannel()
        }}
      />
    )
  } else if (isChannelDetailLoading) {
    formContent = <ChannelEditorLoadingState />
  } else {
    formContent = (
      <ChannelConfiguration
        section={configurationSection}
        onSectionChange={setConfigurationSection}
        statuses={configuration.sections}
        badges={{
          routing: {
            count: mappingCount,
            label: t('{{count}} model mapping(s)', { count: mappingCount }),
          },
        }}
        connection={<ChannelConnectionFields editor={editor} />}
        models={<ChannelModelFields editor={editor} />}
        quickOptions={
          viewportWide ? null : (
            <ChannelQuickOptions
              channelType={currentType}
              sensitiveLocked={sensitiveLocked}
              disabled={isSubmitting}
              confirmEnablePassthrough={confirmEnablePassthrough}
            />
          )
        }
        routing={<ChannelRoutingFields editor={editor} />}
        request={<ChannelRequestFields editor={editor} />}
        other={<ChannelTransportFields editor={editor} />}
      />
    )
  }
  return formContent
}
