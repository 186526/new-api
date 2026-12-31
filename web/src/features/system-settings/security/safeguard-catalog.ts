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
import { getModels } from '@/features/models/api'
import type { Model } from '@/features/models/types'
import { requireServerSuccess } from '@/lib/server-error-message'

import { SYSTEM_ONE_ENDPOINT } from './safeguard-form'

const MODEL_PAGE_SIZE = 100
const MODEL_PAGE_LIMIT = 20

type ModelCatalog = {
  names: string[]
  systemOneNames: string[]
}

function modelEndpoints(model: Model): string[] {
  return model.supported_endpoints ?? []
}

export async function fetchModelCatalog(): Promise<ModelCatalog> {
  const names: string[] = []
  const systemOneNames: string[] = []
  for (let page = 1; page <= MODEL_PAGE_LIMIT; page += 1) {
    const response = requireServerSuccess(
      await getModels({
        include_channel_models: true,
        p: page,
        page_size: MODEL_PAGE_SIZE,
      })
    )
    const items = response.data?.items ?? []
    for (const item of items) {
      names.push(item.model_name)
      if (
        modelEndpoints(item).some((endpoint) =>
          [
            SYSTEM_ONE_ENDPOINT,
            'openai_decisions',
            'gemini_decisions',
          ].includes(endpoint)
        )
      ) {
        systemOneNames.push(item.model_name)
      }
    }
    const total = response.data?.total ?? names.length
    if (items.length === 0 || names.length >= total) break
  }
  return { names, systemOneNames }
}
