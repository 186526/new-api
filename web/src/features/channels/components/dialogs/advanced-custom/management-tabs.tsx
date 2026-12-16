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

import { TabsContent } from '@/components/ui/tabs'

import {
  ADVANCED_CUSTOM_BALANCE_PATH,
  ADVANCED_CUSTOM_MODEL_LIST_PATH,
  ADVANCED_CUSTOM_MODEL_LIST_LABEL,
  ADVANCED_CUSTOM_BALANCE_LABEL,
} from '../../../lib/advanced-custom'
import { ManagementRouteEditor } from './management-route-editor'
import type { AdvancedCustomEditor } from './use-advanced-custom-editor'

export function ModelListTab(props: { editor: AdvancedCustomEditor }) {
  const { t } = useTranslation()

  return (
    <TabsContent value='models' className='p-4'>
      <ManagementRouteEditor
        route={props.editor.modelListRoute}
        path={ADVANCED_CUSTOM_MODEL_LIST_PATH}
        title={ADVANCED_CUSTOM_MODEL_LIST_LABEL}
        description={t(
          'This route is used only by channel management to discover upstream models.'
        )}
        onChange={(route) =>
          props.editor.changeManagementRoute(
            ADVANCED_CUSTOM_MODEL_LIST_PATH,
            route
          )
        }
      />
    </TabsContent>
  )
}

export function BalanceTab(props: { editor: AdvancedCustomEditor }) {
  const { t } = useTranslation()

  return (
    <TabsContent value='balance' className='p-4'>
      <ManagementRouteEditor
        route={props.editor.balanceRoute}
        path={ADVANCED_CUSTOM_BALANCE_PATH}
        title={ADVANCED_CUSTOM_BALANCE_LABEL}
        description={t(
          'This route is used only by channel management to query the upstream balance.'
        )}
        onChange={(route) =>
          props.editor.changeManagementRoute(
            ADVANCED_CUSTOM_BALANCE_PATH,
            route
          )
        }
      />
    </TabsContent>
  )
}
