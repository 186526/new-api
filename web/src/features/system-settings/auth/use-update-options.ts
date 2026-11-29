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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import i18next from 'i18next'
import { toast } from 'sonner'

import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { UpdateOptionRequest, UpdateOptionResponse } from '../types'

export type UpdateOptionsRequest = {
  options: UpdateOptionRequest[]
}

/**
 * The authentication forms save several settings that only make sense as a
 * set: an enable flag and the Client ID it requires. Sending them one request
 * per key would let the server validate the flag before the credential arrives,
 * so the whole set goes out as one request that is checked as a unit.
 */
export function useUpdateOptions() {
  const queryClient = useQueryClient()

  return useMutation({
    mutationFn: async (request: UpdateOptionsRequest) => {
      const res = await api.put<UpdateOptionResponse>(
        '/api/option/batch',
        request
      )
      return requireServerSuccess(res.data)
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['system-options'] })
      queryClient.invalidateQueries({ queryKey: ['status'] })
      try {
        window.localStorage.removeItem('status')
      } catch {
        /* Storage may be disabled. */
      }
      toast.success(i18next.t('Setting updated successfully'))
    },
    onError: (error: Error) => {
      handleServerError(error, i18next.t('Failed to update setting'))
    },
  })
}
