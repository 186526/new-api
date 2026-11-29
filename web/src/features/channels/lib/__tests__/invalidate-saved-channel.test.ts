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
import { QueryClient } from '@tanstack/react-query'
import { describe, expect, test } from 'vitest'

import { channelsQueryKeys, invalidateSavedChannel } from '../channel-actions'

// The endpoint support notice answers from the saved channel type. Saving an
// edit can change that type, so its cached read has to be dropped, otherwise
// reopening the drawer within staleTime keeps reporting the old protocols.
describe('invalidateSavedChannel', () => {
  test('marks the endpoint support read of the saved channel stale', async () => {
    const queryClient = new QueryClient()
    const supportKey = channelsQueryKeys.endpointSupport(7)
    queryClient.setQueryData(supportKey, { chat: true, responses: true })

    invalidateSavedChannel(queryClient, 7)

    expect(queryClient.getQueryState(supportKey)?.isInvalidated).toBe(true)
  })

  test('drops the lists and detail reads of the saved channel too', () => {
    const queryClient = new QueryClient()
    const detailKey = channelsQueryKeys.detail(7)
    queryClient.setQueryData(detailKey, { id: 7 })

    invalidateSavedChannel(queryClient, 7)

    expect(queryClient.getQueryState(detailKey)?.isInvalidated).toBe(true)
  })

  test('leaves another channel untouched', () => {
    const queryClient = new QueryClient()
    const otherKey = channelsQueryKeys.endpointSupport(8)
    queryClient.setQueryData(otherKey, { chat: true })

    invalidateSavedChannel(queryClient, 7)

    expect(queryClient.getQueryState(otherKey)?.isInvalidated).toBe(false)
  })
})
