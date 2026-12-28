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
import { useQuery } from '@tanstack/react-query'
import { useMemo } from 'react'

import { requireServerSuccess } from '@/lib/server-error-message'

import {
  getAllModels,
  getChannel,
  getChannelDefaultBaseURLs,
  getChannelToolCapabilities,
  getGroups,
  getPrefillGroups,
  getTaskPluginOptions,
} from '../../api'
import {
  createChannelFormSchema,
  routingFormSchema,
  channelsQueryKeys,
} from '../../lib'

type ChannelDrawerOptions = {
  open: boolean
  channelId: number | null
  isEditing: boolean
  sensitiveLocked: boolean
  showProviderPicker: boolean
  canBindTaskPlugin: boolean
}
export function useChannelDrawerData({
  open,
  channelId,
  isEditing,
  sensitiveLocked,
  showProviderPicker,
  canBindTaskPlugin,
}: ChannelDrawerOptions) {
  const { data: toolCatalog, isError: toolCatalogFailed } = useQuery({
    queryKey: ['channels', 'tool-capabilities'],
    queryFn: ({ signal }) => getChannelToolCapabilities(signal),
    enabled: open,
    staleTime: 5 * 60_000,
    retry: false,
    meta: { errorToast: false },
  })
  const toolAwareSchema = useMemo(
    () =>
      sensitiveLocked
        ? routingFormSchema
        : createChannelFormSchema(toolCatalog),
    [sensitiveLocked, toolCatalog]
  )

  const { data: defaultBaseURLs } = useQuery({
    queryKey: channelsQueryKeys.defaultBaseURLs(),
    // Optional hints must not trigger the global error-page redirect.
    queryFn: () => getChannelDefaultBaseURLs().catch(() => null),
    enabled: open,
    staleTime: 5 * 60 * 1000,
  })

  // Fetch channel details if editing
  const {
    data: channelData,
    isLoading: isChannelLoading,
    isError: isChannelError,
    error: channelError,
    refetch: refetchChannel,
  } = useQuery({
    queryKey: channelsQueryKeys.detail(channelId || 0),
    queryFn: async () => requireServerSuccess(await getChannel(channelId || 0)),
    enabled: open && isEditing && Boolean(channelId),
    meta: { errorToast: false },
  })

  // Fetch available groups
  const { data: groupsData, isLoading: isLoadingGroups } = useQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()),
    enabled: open && !showProviderPicker,
  })

  // Fetch all available models
  const { data: allModelsData } = useQuery({
    queryKey: ['channel_models'],
    queryFn: async () => requireServerSuccess(await getAllModels()),
    enabled: open && !showProviderPicker,
  })

  // Fetch prefill model groups
  const { data: prefillGroupsData } = useQuery({
    queryKey: ['prefill_groups', 'model'],
    queryFn: async () => requireServerSuccess(await getPrefillGroups('model')),
    enabled: open && !showProviderPicker,
  })

  const taskPluginOptionsQuery = useQuery({
    queryKey: ['task-plugin-options'],
    queryFn: async () => requireServerSuccess(await getTaskPluginOptions()),
    enabled: open && canBindTaskPlugin,
    meta: { errorToast: false },
  })

  return {
    toolCatalog,
    toolCatalogFailed,
    toolAwareSchema,
    defaultBaseURLs,
    channelData,
    isChannelLoading,
    isChannelError,
    channelError,
    refetchChannel,
    groupsData,
    isLoadingGroups,
    allModelsData,
    prefillGroupsData,
    taskPluginOptionsQuery,
  }
}
