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
import { useTranslation } from 'react-i18next'

import { DynamicPricingBreakdown } from '@/features/pricing/components/dynamic-pricing-breakdown'
import { usePricingData } from '@/features/pricing/hooks/use-pricing-data'
import { pluginUsageSchema } from '@/features/pricing/lib/plugin-pricing'

import type { UsageLog } from '../../../data/schema'
import { decodeBillingExprB64, hasAnyCacheTokens } from '../../../lib/format'
import type { LogOtherData } from '../../../types'
import { DetailRow, DetailSection } from '../log-detail-layout'

// Tiered pricing breakdown (when billing_mode is tiered_expr)
export function TieredPricingPanel(props: {
  log: UsageLog
  other: LogOtherData | null
  isTieredBilling: boolean
  open: boolean
}) {
  const { t } = useTranslation()
  const other = props.other
  const pricingData = usePricingData(props.open && props.isTieredBilling)

  const billingUsageSchema = pluginUsageSchema(
    pricingData.models.find(
      (model) => model.model_name === props.log.model_name
    ),
    other?.admin_info?.task_plugin?.key
  )

  if (!props.isTieredBilling || !other?.expr_b64) return null

  return (
    <DetailSection label={t('Dynamic Pricing')}>
      {other.image_count !== undefined && (
        <DetailRow
          label={t('Billable image count')}
          value={other.image_count}
        />
      )}
      <DynamicPricingBreakdown
        compact
        billingExpr={decodeBillingExprB64(other.expr_b64)}
        matchedTierLabel={other.matched_tier}
        matchedBillingUnit={other.billing_unit}
        matchedFixedPrice={other.fixed_price}
        requestRules={other.request_rules}
        hideCacheColumns={!hasAnyCacheTokens(other)}
        usageSchema={billingUsageSchema}
        usageFacts={other.usage_facts}
      />
    </DetailSection>
  )
}
