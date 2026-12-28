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

const PANCAKE_DASHBOARD_URL = 'https://pancake.waffo.ai/merchant/dashboard'
export function PancakeWebhookGuide() {
  const { t } = useTranslation()

  return (
    <div className='rounded-md bg-blue-50 p-4 text-sm text-blue-900 lg:col-span-2 dark:bg-blue-950 dark:text-blue-100'>
      <p className='mb-2 font-medium'>{t('Webhook Configuration:')}</p>
      <ul className='list-inside list-disc space-y-1'>
        <li>
          {t('Webhook URL (Test):')}{' '}
          <code className='rounded bg-blue-100 px-1 py-0.5 text-xs dark:bg-blue-900'>
            {'<ServerAddress>/api/waffo-pancake/webhook/test'}
          </code>
        </li>
        <li>
          {t('Webhook URL (Production):')}{' '}
          <code className='rounded bg-blue-100 px-1 py-0.5 text-xs dark:bg-blue-900'>
            {'<ServerAddress>/api/waffo-pancake/webhook/prod'}
          </code>
        </li>
        <li>
          {t(
            'Register each URL into the matching Test Mode / Production Mode webhook slot in the Pancake dashboard. Separate endpoints prevent test traffic from accidentally crediting production accounts.'
          )}
        </li>
        <li>
          {t('Configure at:')}{' '}
          <a
            href={PANCAKE_DASHBOARD_URL}
            target='_blank'
            rel='noreferrer'
            className='underline hover:no-underline'
          >
            {t('Waffo Pancake Dashboard')}
          </a>
        </li>
      </ul>
    </div>
  )
}
