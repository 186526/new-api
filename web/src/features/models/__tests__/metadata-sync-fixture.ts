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
import type { MetadataSyncPreview } from '../types'

export const preview: MetadataSyncPreview = {
  source: {
    locale: 'en',
    models_url: 'https://example.test/models.json',
    vendors_url: 'https://example.test/vendors.json',
    version: 'source-v1',
  },
  candidates: [
    {
      model_name: 'new-model',
      scope: 'site',
      kind: 'create',
      record_version: 'new-v1',
      vendor_to_create: 'Example vendor',
      fields: [{ field: 'description', local: '', upstream: 'New metadata' }],
    },
    {
      model_name: 'existing-model',
      scope: 'site',
      kind: 'update',
      record_version: 'existing-v1',
      fields: [
        { field: 'description', local: 'Local', upstream: 'Updated' },
        { field: 'status', local: 1, upstream: 0 },
      ],
    },
    {
      model_name: 'protected-model',
      scope: 'site',
      kind: 'blocked',
      record_version: 'protected-v1',
      fields: [],
    },
  ],
}
