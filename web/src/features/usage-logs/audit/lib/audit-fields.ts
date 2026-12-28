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
import type { TFunction } from 'i18next'

import type { PermissionResourceDef } from '@/lib/admin-permissions'

export type AuditDetailField = {
  label: string
  value: unknown
  copyable?: boolean
}

export type AuditDetailOptions = {
  // Labels for stored access token scopes; omitted until they have loaded.
  scopeResources?: PermissionResourceDef[]
}

export function isAuditDetailObject(
  value: unknown
): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

export function auditFieldLabel(key: string, t: TFunction): string {
  switch (key) {
    case 'status':
      return t('Status')
    case 'role':
      return t('Role')
    case 'changed_fields':
      return t('Changed Fields')
    case 'changed':
      return t('State changed')
    case 'count':
      return t('Count')
    case 'total':
      return t('Total')
    case 'requested_redemption_ids':
      return t('Requested redemption code IDs')
    case 'requested_ids':
      return t('Requested token IDs')
    case 'returned_ids':
      return t('Returned token IDs')
    case 'requested_ids_truncated':
      return t('Requested token IDs truncated')
    case 'expired_time':
      return t('Expiration Time')
    case 'remain_quota':
      return t('Remaining quota')
    case 'unlimited_quota':
      return t('Unlimited Quota')
    case 'model_limits_enabled':
      return t('Model limits enabled')
    case 'model_limits':
      return t('Model Limits')
    case 'allow_ips':
      return t('IP Whitelist (supports CIDR)')
    case 'allow_user_quota_query':
      return t('Allow querying user quota')
    case 'auto_groups':
      return t('Auto Group Chain')
    case 'cross_group_retry':
      return t('Cross-group retry')
    case 'sourceId':
      return t('Source ID')
    case 'id':
      return 'ID'
    case 'name':
      return t('Name')
    case 'username':
      return t('Username')
    case 'target_user_id':
      return t('User ID')
    case 'plan_id':
      return t('Plan ID')
    case 'plan_title':
      return t('Plan Title')
    case 'reset_count':
      return t('Reset Count')
    case 'user_count':
      return t('User Count')
    case 'advance_reset_time':
      return t('Advance next reset time')
    case 'bindingType':
      return t('Binding Type')
    case 'from':
      return t('Previous value')
    case 'to':
      return t('New value')
    case 'action':
      return t('Operation')
    case 'method':
      return t('Authentication Method')
    case 'key':
      return t('Key')
    case 'tag':
      return t('Tag')
    case 'group':
      return t('Group')
    case 'models':
      return t('Models')
    case 'type':
      return t('Type')
    case 'base_url':
      return t('Base URL')
    case 'quota':
      return t('Quota')
    case 'admin_info':
      return t('Operator Admin')
    case 'audit_info':
      return t('Request')
    case 'token_id':
      return t('Token ID')
    case 'token_ref':
      return t('Token identifier')
    case 'scopes':
      return t('Permissions')
    case 'previous_scopes':
      return t('Previous permissions')
    case 'expires_at':
      return t('Expiration')
    case 'required_scope':
      return t('Required permission')
    case 'failure_reason':
      return t('Failure reason')
    case 'legacy':
      return t('Legacy token')
    case 'revoked_access_tokens':
      return t('Revoked access tokens')
    case 'verification_method':
      return t('Verification method')
    case 'password_reset':
      return t('Reset password')
    case 'admin_permissions_updated':
      return t('Admin permissions updated')
    case 'provider_id':
      return t('Provider ID')
    default:
      return key
  }
}
