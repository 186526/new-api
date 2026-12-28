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
import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { testExtensionSample, type PluginRelease } from '../api'
import { parseConfig } from '../lib/extension-config'

const stages = ['ingress', 'request', 'outbound', 'egress', 'reply', 'report']
type Props = { release: PluginRelease; config?: Record<string, unknown> }

export function ExtensionSample({ release, config }: Props) {
  const { t } = useTranslation()
  const [stage, setStage] = useState('request')
  const [body, setBody] = useState('{}')
  const [invalid, setInvalid] = useState(false)
  const test = useMutation({ mutationFn: testExtensionSample, gcTime: 0 })
  const run = () => {
    const parsed = parseConfig(body)
    test.reset()
    setInvalid(!parsed || !config)
    if (!parsed || !config) return
    test.mutate({ release_id: release.id, config, stage, body: parsed })
  }
  return (
    <section className='space-y-3 border-t pt-3'>
      {release.kind === 'request' && (
        <Combobox
          aria-label={t('Stage')}
          options={stages.map((value) => ({ label: value, value }))}
          value={stage}
          onValueChange={(value) => {
            if (value) setStage(value)
          }}
        />
      )}
      <Label htmlFor='sample-body'>{t('Sample request')}</Label>
      <Textarea
        id='sample-body'
        value={body}
        onChange={(event) => setBody(event.target.value)}
        className='font-mono text-xs'
        spellCheck={false}
      />
      <Button
        variant='outline'
        type='button'
        onClick={run}
        disabled={test.isPending}
      >
        {t('Run test')}
      </Button>
      {invalid && (
        <p className='text-destructive' role='alert'>
          {t('Enter a JSON object')}
        </p>
      )}
      {test.isError && (
        <p className='text-destructive' role='alert'>
          {getServerErrorMessage(test.error)}
        </p>
      )}
      {test.isSuccess && (
        <pre className='bg-muted max-h-56 overflow-auto rounded p-2 text-xs whitespace-pre-wrap'>
          {JSON.stringify(test.data, null, 2)}
        </pre>
      )}
    </section>
  )
}
