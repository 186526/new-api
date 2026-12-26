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

import { Dialog } from '@/components/dialog'
import { StatusBadge, type StatusBadgeProps } from '@/components/status-badge'
import { cn } from '@/lib/utils'

import type { UsageLog } from '../../data/schema'
import {
  isViolationFeeLog,
  parseLogOther,
  renderAuditContent,
  renderLogContent,
} from '../../lib/format'
import { getLogTypeConfig } from '../../lib/utils'
import { AudioTokensPanel } from './details/audio-tokens-panel'
import { AuditPanel } from './details/audit-panel'
import { BillingBreakdownPanel } from './details/billing-breakdown-panel'
import { BillingPathRow } from './details/billing-path-row'
import { ContentPanel } from './details/content-panel'
import { OverviewPanel } from './details/overview-panel'
import { ParamOverridePanel } from './details/param-override-panel'
import { PolicyPanel } from './details/policy-panel'
import { RefundDetailsPanel } from './details/refund-details-panel'
import { RejectReasonPanel } from './details/reject-reason-panel'
import { RequestConversionPanel } from './details/request-conversion-panel'
import { RequestFlagsPanel } from './details/request-flags-panel'
import { ResponseModelPanel } from './details/response-model-panel'
import { SafeguardVerdictPanel } from './details/safeguard-verdict-panel'
import { StreamStatusPanel } from './details/stream-status-panel'
import { SubscriptionPanel } from './details/subscription-panel'
import { TaskPluginPanel } from './details/task-plugin-panel'
import { TieredPricingPanel } from './details/tiered-pricing-panel'
import { TokenBreakdownPanel } from './details/token-breakdown-panel'
import { TopupAuditPanel } from './details/topup-audit-panel'
import { ViolationFeePanel } from './details/violation-fee-panel'
import { GatewayDiagnostics } from './gateway-diagnostics'
import { RequestObservationDetails } from './request-observation-details'
import { RequestShapeDetails } from './request-shape-details'

interface DetailsDialogProps {
  log: UsageLog
  isAdmin: boolean
  isRoot: boolean
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function DetailsDialog(props: DetailsDialogProps) {
  const { t } = useTranslation()
  const other = parseLogOther(props.log.other)
  const typeConfig = getLogTypeConfig(props.log.type)

  const isViolation = isViolationFeeLog(other)
  const isRefund = props.log.type === 6
  const isConsume = props.log.type === 2
  const isTopup = props.log.type === 1
  const isSubscription = other?.billing_source === 'subscription'
  const isTieredBilling =
    isConsume &&
    !isViolation &&
    other?.billing_mode === 'tiered_expr' &&
    !!other?.expr_b64

  // Top-up, audit, and login logs share the language-independent descriptor.
  const operationText = renderAuditContent(other, t)
  const details =
    (isTopup ? operationText : null) ??
    renderLogContent(other, t) ??
    props.log.content ??
    ''

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={
        <>
          {t('Log Details')}
          <StatusBadge
            label={t(typeConfig.label)}
            variant={typeConfig.color as StatusBadgeProps['variant']}
            size='sm'
            copyable={false}
          />
        </>
      }
      description={t('View the complete details for this log entry')}
      contentClassName={cn(
        'min-w-0 overflow-hidden',
        'max-sm:max-h-(--dialog-available-height) max-sm:w-[calc(100vw-1.5rem)] max-sm:max-w-[calc(100vw-1.5rem)] max-sm:p-4',
        isTieredBilling ? 'sm:max-w-4xl lg:max-w-5xl' : 'sm:max-w-lg'
      )}
      headerClassName='max-sm:gap-1'
      titleClassName='flex items-center gap-2 text-base'
      descriptionClassName='sr-only'
      contentHeight='min(72dvh, 720px)'
      bodyClassName='pr-2 sm:pr-4'
    >
      <div className='w-full max-w-full min-w-0 space-y-2.5 overflow-x-hidden py-1 sm:space-y-3'>
        <OverviewPanel log={props.log} other={other} isAdmin={props.isAdmin} />

        <RequestConversionPanel
          log={props.log}
          other={other}
          isAdmin={props.isAdmin}
        />

        <RequestObservationDetails other={other} isAdmin={props.isAdmin} />
        <RequestShapeDetails other={other} isAdmin={props.isAdmin} />
        <GatewayDiagnostics other={other} isAdmin={props.isAdmin} />

        <SafeguardVerdictPanel other={other} />
        <PolicyPanel other={other} isAdmin={props.isAdmin} />
        <RejectReasonPanel other={other} isAdmin={props.isAdmin} />

        {isViolation && <ViolationFeePanel log={props.log} other={other} />}
        {isRefund && <RefundDetailsPanel other={other} />}

        <TaskPluginPanel
          other={other}
          isAdmin={props.isAdmin}
          isRoot={props.isRoot}
        />
        <TopupAuditPanel
          other={other}
          isTopup={isTopup}
          isAdmin={props.isAdmin}
        />

        <AuditPanel
          log={props.log}
          other={other}
          isAdmin={props.isAdmin}
          operationText={operationText}
        />

        <AudioTokensPanel other={other} />

        <RequestFlagsPanel other={other} />

        <ResponseModelPanel log={props.log} other={other} />

        {isDisplayableType(props.log.type) && other && (
          <TokenBreakdownPanel log={props.log} other={other} />
        )}

        {isConsume && other && !isViolation && (
          <BillingBreakdownPanel
            log={props.log}
            other={other}
            isAdmin={props.isAdmin}
          />
        )}

        <TieredPricingPanel
          log={props.log}
          other={other}
          isTieredBilling={isTieredBilling}
          open={props.open}
        />

        <BillingPathRow
          other={other}
          show={props.isAdmin && !isConsume && props.log.type !== 6}
        />

        <StreamStatusPanel other={other} />

        <SubscriptionPanel other={other} show={isSubscription} />

        <ParamOverridePanel other={other} />

        <ContentPanel details={details} />
      </div>
    </Dialog>
  )
}

function isDisplayableType(type: number): boolean {
  return [0, 2, 5, 6].includes(type)
}
