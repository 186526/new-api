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
import { Loader2, Download } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Progress } from '@/components/ui/progress'

import type { PullProgress } from '../../lib/ollama-utils'

type OllamaPullControlsProps = {
  channelId?: number
  pullName: string
  setPullName: (value: string) => void
  isPulling: boolean
  pullModel: () => Promise<void>
  pullProgress: PullProgress | null
}

export function OllamaPullControls(props: OllamaPullControlsProps) {
  const { t } = useTranslation()
  return (
    <div className='flex-1 space-y-2'>
      <Label htmlFor='ollama-pull'>{t('Pull model')}</Label>
      <div className='flex gap-2'>
        <Input
          id='ollama-pull'
          placeholder={t('e.g. llama3.1:8b')}
          value={props.pullName}
          onChange={(e) => props.setPullName(e.target.value)}
          disabled={!props.channelId || props.isPulling}
        />
        <Button
          onClick={() => void props.pullModel()}
          disabled={!props.channelId || props.isPulling}
        >
          {props.isPulling ? (
            <>
              <Loader2 className='mr-2 h-4 w-4 animate-spin' />
              {t('Pulling...')}
            </>
          ) : (
            <>
              <Download className='mr-2 h-4 w-4' />
              {t('Pull')}
            </>
          )}
        </Button>
      </div>
      {props.pullProgress && (
        <div className='space-y-2'>
          <div className='text-muted-foreground text-xs'>
            {t('Status:')} {String(props.pullProgress.status || '-')}
          </div>
          <Progress
            value={
              typeof props.pullProgress.completed === 'number' &&
              typeof props.pullProgress.total === 'number' &&
              props.pullProgress.total > 0
                ? Math.min(
                    100,
                    Math.round(
                      (props.pullProgress.completed /
                        props.pullProgress.total) *
                        100
                    )
                  )
                : 0
            }
          />
        </div>
      )}
    </div>
  )
}
