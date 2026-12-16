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
import type { AdvancedCustomRoute } from '../../../types'
import type { AdvancedCustomEditorTab } from './types'

export const longSelectContentClass = 'w-[360px] max-w-[calc(100vw-2rem)]'
export const longSelectItemClass =
  'items-start py-2 [&_[data-slot=select-item-text]]:min-w-0 [&_[data-slot=select-item-text]]:shrink [&_[data-slot=select-item-text]]:whitespace-normal'
export const routeEditorGridClassName =
  'lg:grid-cols-[minmax(9rem,0.9fr)_minmax(0,1fr)_minmax(0,1.25fr)_minmax(0,1.1fr)_minmax(0,0.85fr)_5.5rem_7rem]'
export const upstreamPathDescriptionKey =
  'Use a path to append it to the channel Base URL, or enter a full URL to override the Base URL for this route.'
export const passThroughDescriptionKey =
  'Send the original request body to upstream without conversion. Only available for native forwarding routes.'
export const catchAllOrderErrorMessage =
  'Catch-all route must be last for the same incoming path'
export const emptyAdvancedRoutes: AdvancedCustomRoute[] = []
export const advancedCustomTabs = new Set<AdvancedCustomEditorTab>([
  'forwarding',
  'models',
  'balance',
  'json',
])
