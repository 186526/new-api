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

import { JsonCodeEditor } from '@/components/json-code-editor'
import { TabsContent } from '@/components/ui/tabs'

import {
  getAdvancedCustomTemplateConfig,
  stringifyAdvancedCustomConfig,
} from '../../../lib/advanced-custom'
import type { AdvancedCustomEditor } from './use-advanced-custom-editor'

export function JsonTab(props: { editor: AdvancedCustomEditor }) {
  const { t } = useTranslation()

  return (
    <TabsContent value='json' className='p-4'>
      <JsonCodeEditor
        value={props.editor.jsonText}
        onChange={props.editor.handleJsonChange}
        placeholder={stringifyAdvancedCustomConfig(
          getAdvancedCustomTemplateConfig(props.editor.templateKey)
        )}
        heightClassName='h-[420px] min-h-[420px] max-h-[420px]'
        aria-invalid={Boolean(props.editor.jsonError)}
        ariaLabel={t('Advanced text editing')}
      />
      <p className='text-muted-foreground mt-2 text-xs'>
        {t('Edit JSON text directly. Format will be validated on save.')}
      </p>
      {props.editor.jsonError ? (
        <p className='text-destructive mt-1 text-xs'>
          {props.editor.jsonError}
        </p>
      ) : null}
    </TabsContent>
  )
}
