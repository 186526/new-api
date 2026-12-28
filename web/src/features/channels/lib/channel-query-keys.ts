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
import type { QueryClient } from '@tanstack/react-query'

// ============================================================================
// Query Keys
// ============================================================================
export const channelsQueryKeys = {
  all: ['channels'] as const,
  defaultBaseURLs: () =>
    [...channelsQueryKeys.all, 'default_base_urls'] as const,
  lists: () => [...channelsQueryKeys.all, 'list'] as const,
  list: (params: Record<string, unknown>) =>
    [...channelsQueryKeys.lists(), params] as const,
  details: () => [...channelsQueryKeys.all, 'detail'] as const,
  detail: (id: number) => [...channelsQueryKeys.details(), id] as const,
  // The endpoint support notice answers from the channel type, so a saved type
  // change has to drop it. It sits under `all` so a whole-tree refresh, such as
  // the upstream model update, also drops it.
  endpointSupport: (id: number) =>
    [...channelsQueryKeys.all, 'endpoint-support', id] as const,
}

// ============================================================================
// Single Channel Actions
// ============================================================================

/**
 * Drop the cached reads of one channel after it was saved. The endpoint support
 * notice answers from the channel type, which the drawer can change while
 * editing, so a stale entry would keep reporting the old type's protocols.
 */
export function invalidateSavedChannel(
  queryClient: QueryClient,
  channelId: number
): void {
  queryClient.invalidateQueries({ queryKey: channelsQueryKeys.lists() })
  queryClient.invalidateQueries({
    queryKey: channelsQueryKeys.detail(channelId),
  })
  queryClient.invalidateQueries({
    queryKey: channelsQueryKeys.endpointSupport(channelId),
  })
}
