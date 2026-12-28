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
import { lazy, Suspense, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'

const Traffic = lazy(() => import('./traffic-panel'))
const Budgets = lazy(() => import('./budget-panel'))
const ExactCache = lazy(() => import('./exact-cache-panel'))

export function GatewayOperations() {
  const { t } = useTranslation()
  const [selection, setSelection] = useState<string>()
  const panels = [
    { key: 'traffic', label: t('Traffic experiments'), content: Traffic },
    { key: 'budget', label: t('Rolling budgets'), content: Budgets },
    { key: 'cache', label: t('Exact response cache'), content: ExactCache },
  ]
  const active = panels.find((panel) => panel.key === selection)
  return (
    <div className='mt-4 min-w-0 space-y-3'>
      <div className='flex flex-wrap gap-2'>
        {panels.map((panel) => (
          <Button
            key={panel.key}
            type='button'
            size='sm'
            variant={selection === panel.key ? 'secondary' : 'outline'}
            aria-expanded={selection === panel.key}
            onClick={() =>
              setSelection(selection === panel.key ? undefined : panel.key)
            }
          >
            {panel.label}
          </Button>
        ))}
      </div>
      {active && (
        <Suspense fallback={<LoadingState inline />}>
          <active.content />
        </Suspense>
      )}
    </div>
  )
}
