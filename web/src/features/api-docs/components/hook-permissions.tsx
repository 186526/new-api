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

import { HookStage } from './hook-section'

export function PermissionsSection() {
  const { t } = useTranslation()
  const rows: [string, string, string][] = [
    ['request · body', 'Yes', 'Yes'],
    ['request · headers', 'Yes', 'No'],
    ['response · headers', 'Yes', 'X-Hook-*'],
    ['ctx.tools.search', 'Yes', 'allow_search'],
    ['ctx.tools.fetch', 'Yes', 'allow_fetch'],
    ['ctx.tools.safeguard', 'Yes', 'allow_safeguard'],
    ['ctx.tools.decide', 'Yes', 'allow_decide'],
    ['it.model / prefer_model', 'Yes', 'allow_model_rewrite'],
    ['respond', 'Yes', 'allow_respond'],
    ['prefer_group', 'Yes', 'allow_routing_hints'],
    ['hookUtils.hmac_sha256 / uuid / kv', 'Yes', 'No'],
    ['upstream.request / upstream.error', 'Yes', 'No'],
    ['channel_tags / exclude_channels', 'Yes', 'allow_routing_hints'],
    [t('hooksGuide.learn.lifecycle'), 'Yes', 'No'],
  ]
  return (
    <HookStage
      title={t('hooksGuide.permissions.title', {
        defaultValue: 'What each side may change',
      })}
    >
      <p className='text-muted-foreground'>
        {t('hooksGuide.permissions.body', {
          defaultValue:
            'Both kinds of script run under the same rules. A user script that asks for something it may not change is answered with a pass, and the gateway records why in the request log.',
        })}
      </p>
      <div className='overflow-x-auto'>
        <table className='w-full text-sm'>
          <thead>
            <tr className='border-b'>
              <th className='py-2 pe-4 text-start font-medium'>
                {t('hooksGuide.permissions.capability', {
                  defaultValue: 'Capability',
                })}
              </th>
              <th className='py-2 pe-4 text-start font-medium'>
                {t('hooksGuide.permissions.admin', {
                  defaultValue: 'Administrator script',
                })}
              </th>
              <th className='py-2 text-start font-medium'>
                {t('hooksGuide.permissions.user', {
                  defaultValue: 'User script',
                })}
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.map(([capability, admin, user]) => (
              <tr key={capability} className='border-b last:border-0'>
                <td className='py-2 pe-4 font-mono text-xs'>{capability}</td>
                <td className='text-muted-foreground py-2 pe-4'>
                  {t(admin, { defaultValue: admin })}
                </td>
                <td className='text-muted-foreground py-2'>
                  {user.startsWith('allow_')
                    ? user
                    : t(user, { defaultValue: user })}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </HookStage>
  )
}
