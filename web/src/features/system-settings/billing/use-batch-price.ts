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
import { useState } from 'react'

import { useSystemOptions } from '../hooks/use-system-options'
import type { UpdateOptionRequest } from '../types'

const versionKey = 'batch_settlement_setting.pricing_version'
const fallbackKey = 'batch_settlement_setting.fallback_usd'
const legacyKey = 'batch_settlement_setting.precharge_per_request'

export function useBatchPrice() {
  const { data } = useSystemOptions()
  const option = (key: string) =>
    data?.data.find((item) => item.key === key)?.value
  const fallback = option(fallbackKey)
  const legacy = option(legacyKey)
  const version = option(versionKey)
  const supportsUsd = fallback !== undefined && version !== undefined
  const oldPricing = Number(version) !== 2 && Number(legacy) >= 0
  const available = supportsUsd || oldPricing
  const [switchToUsd, setSwitch] = useState(false)
  const [draft, setDraft] = useState<string>()
  const inQuota = oldPricing && !switchToUsd
  const stored = inQuota ? legacy : fallback
  const value = draft ?? stored ?? ''
  const valid =
    !available ||
    (value.trim() !== '' &&
      Number.isFinite(Number(value)) &&
      Number(value) >= 0)
  const changes: UpdateOptionRequest[] = []
  if (available && (value !== stored || (oldPricing && switchToUsd))) {
    if (inQuota) {
      changes.push({ key: legacyKey, value: Number(value) })
    } else {
      changes.push(
        { key: versionKey, value: 2 },
        { key: fallbackKey, value: Number(value) }
      )
    }
  }
  return {
    available,
    canSwitch: oldPricing && supportsUsd,
    inQuota,
    value,
    valid,
    changes,
    setDraft,
    toggle: (checked: boolean) => {
      setSwitch(checked)
      setDraft(undefined)
    },
    reset: () => {
      setSwitch(false)
      setDraft(undefined)
    },
  }
}
