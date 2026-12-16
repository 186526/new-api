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
import { LogIn, ShieldCheck, UserCog } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { AuditDetailFields } from '../../../audit/components/audit-detail-fields'
import type { UsageLog } from '../../../data/schema'
import { buildQuotaAuditOperation } from '../../../lib/quota-audit-operation'
import type { LogOtherData } from '../../../types'
import { DetailRow, DetailSection } from '../log-detail-layout'

// Maps a channel-update changed-field token (as recorded by the backend audit)
// to its i18n label key for display in the audit details.
const CHANNEL_FIELD_LABELS: Record<string, string> = {
  status: 'Status',
  models: 'Models',
  group: 'Group',
  type: 'Type',
  base_url: 'Base URL',
  key: 'Key',
}

// Top-up quota operation (type=1) and the manage/login audit records
export function AuditPanel(props: {
  log: UsageLog
  other: LogOtherData | null
  isAdmin: boolean
  operationText: string | null
}) {
  const { t } = useTranslation()
  const other = props.other
  const adminInfo = other?.admin_info
  const isTopup = props.log.type === 1
  const isManage = props.log.type === 3
  const isLogin = props.log.type === 7

  // Top-up, audit, and login logs share the language-independent descriptor.
  const quotaOperation = isTopup
    ? buildQuotaAuditOperation(
        other?.op?.action ?? '',
        other?.op?.params ?? {},
        true,
        t
      )
    : null
  const operationText = props.operationText
  const auditRoute = isManage && props.isAdmin ? other?.audit_info : undefined

  // Channel update records which fields changed (stable field tokens); render
  // them with their localized labels for admins.
  const changedFieldTokens =
    isManage &&
    props.isAdmin &&
    Array.isArray(other?.op?.params?.changed_fields)
      ? (other.op.params.changed_fields as string[])
      : []
  const changedFieldsText = changedFieldTokens
    .map((field) => t(CHANNEL_FIELD_LABELS[field] ?? field))
    .join(', ')
  const showManageAuditSection =
    isManage && props.isAdmin && (operationText != null || auditRoute != null)

  const loginAuditFields = isLogin
    ? ([
        other?.login_method && {
          label: t('Login Method'),
          value: String(other.login_method),
        },
        props.log.ip && {
          label: t('IP Address'),
          value: props.log.ip,
        },
        other?.user_agent && {
          label: t('User Agent'),
          value: String(other.user_agent),
        },
      ].filter(Boolean) as Array<{ label: string; value: string }>)
    : []

  const manageOperator = (() => {
    if (!isManage || !props.isAdmin || !adminInfo) return null
    const username = adminInfo.admin_username
    const id = adminInfo.admin_id
    const hasUsername = username != null && String(username).trim() !== ''
    const hasId = id != null && String(id).trim() !== ''
    if (!hasUsername && !hasId) return null
    if (hasUsername && hasId) return `${username} (ID: ${id})`
    if (hasUsername) return String(username)
    return `ID: ${id}`
  })()
  const authMethodLabel = (() => {
    if (!isManage || !props.isAdmin || !adminInfo?.auth_method) return ''
    if (adminInfo.auth_method === 'access_token') return t('Access Token')
    if (adminInfo.auth_method === 'session') return t('Session')
    return String(adminInfo.auth_method)
  })()

  return (
    <>
      {quotaOperation && (
        <DetailSection label={t('Quota adjustment details')}>
          <AuditDetailFields fields={quotaOperation.fields} />
        </DetailSection>
      )}

      {/* Manage operator (type=3, admin only) */}
      {manageOperator && (
        <DetailRow
          label={
            <span className='flex items-center gap-1.5'>
              <UserCog
                className='text-muted-foreground size-3.5'
                aria-hidden='true'
              />
              {t('Operator Admin')}
            </span>
          }
          value={manageOperator}
          mono
        />
      )}

      {/* Operation audit info (type=3, admin only) */}
      {showManageAuditSection && (
        <DetailSection
          icon={<ShieldCheck className='size-3.5' aria-hidden='true' />}
          iconTone='info'
          label={t('Operation Audit Info')}
        >
          {operationText != null && (
            <DetailRow label={t('Operation')} value={operationText} />
          )}
          {authMethodLabel !== '' && (
            <DetailRow
              label={t('Authentication Method')}
              value={authMethodLabel}
            />
          )}
          {changedFieldsText !== '' && (
            <DetailRow label={t('Changed Fields')} value={changedFieldsText} />
          )}
          {auditRoute?.method && auditRoute?.route && (
            <DetailRow
              label={t('Request')}
              value={`${auditRoute.method} ${auditRoute.route}`}
              mono
            />
          )}
          {auditRoute?.status != null && (
            <DetailRow
              label={t('Result')}
              value={
                auditRoute.success
                  ? `${t('Success')} (${auditRoute.status})`
                  : `${t('Failed')} (${auditRoute.status})`
              }
              mono
            />
          )}
        </DetailSection>
      )}

      {/* Login audit info (type=7) */}
      {isLogin && loginAuditFields.length > 0 && (
        <DetailSection
          icon={<LogIn className='size-3.5' aria-hidden='true' />}
          iconTone='info'
          label={t('Login Info')}
        >
          {operationText != null && (
            <DetailRow label={t('Operation')} value={operationText} />
          )}
          {loginAuditFields.map((field) => (
            <DetailRow
              key={field.label}
              label={field.label}
              value={field.value}
              mono
            />
          ))}
        </DetailSection>
      )}
    </>
  )
}
