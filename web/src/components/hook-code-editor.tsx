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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { useDebounce } from '@/hooks/use-debounce'
import { formatNumber } from '@/lib/format'

import {
  MonacoEditor,
  type MonacoEditorProps,
  type HookScope,
} from './monaco-editor'

type HookEditorProps = Omit<MonacoEditorProps, 'hookScope' | 'language'> & {
  hookScope: HookScope
  maxBytes?: number
}

export function HookCodeEditor({ maxBytes, ...props }: HookEditorProps) {
  const { t } = useTranslation()
  const settled = useDebounce(props.value, 200)
  const bytes = useMemo(
    () => new TextEncoder().encode(settled).byteLength,
    [settled]
  )
  const max = maxBytes ?? (props.hookScope === 'user' ? 32768 : 524288)
  return (
    <>
      <MonacoEditor {...props} language='typescript' />
      <div className='text-muted-foreground px-2 py-1 text-end text-xs'>
        {t('{{used}} / {{limit}} bytes', {
          used: formatNumber(bytes),
          limit: formatNumber(max),
        })}
      </div>
    </>
  )
}
