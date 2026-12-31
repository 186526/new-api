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
import { Link } from '@tanstack/react-router'
import { Trans, useTranslation } from 'react-i18next'

import {
  lifecycleExamples,
  type Lifecycle,
} from '@/features/system-settings/hooks/lifecycle-examples'

import { HookCode } from './hook-code'
import { HookSection, HookStage } from './hook-section'

const policy = 'default · skip · apply · reject'
const actions: Record<Lifecycle, string> = {
  media: 'keep · replace · drop · reject',
  reasoning: policy,
  imageCompression:
    'default · skip · reject / [{ id, action: "default" | "skip" | "compress" }]',
  imageEviction: policy,
  context: policy,
  toolPolicy: policy,
  toolResult: policy,
  sampling: policy,
  routing: policy,
  retry: 'default · skip',
  streamFrame: 'default · skip · apply',
  finish: 'default · skip · apply',
}

const toolImages = `media
  .on({ kind: 'image' })
  .where(item => item.source === 'tool_result')
  .addHook(() => ({
    action: 'replace',
    text: 'YOU ARE NOT ALLOWED TO READ MULTIMEDIA IN THIS SESSION, USE TEXT MESSAGE ONLY',
  }))`

function LifecycleExample({ name, note }: { name: Lifecycle; note: string }) {
  const { t } = useTranslation()
  const { script, input } = lifecycleExamples[name]
  const hash = `hooks-${name}`
  return (
    <details id={hash} className='min-w-0 scroll-mt-24 px-4'>
      <summary className='cursor-pointer py-3'>
        <code className='me-3 inline-block font-semibold sm:min-w-40'>
          {name}
        </code>
        {t(`hooksGuide.learn.${name}`)}
      </summary>
      <div className='flex min-w-0 flex-col gap-3 pb-5'>
        <div className='flex flex-wrap items-baseline justify-between gap-2'>
          <p className='min-w-0 break-words'>
            {t('hooksGuide.learn.actions')}{' '}
            <code className='text-xs'>{actions[name]}</code>
          </p>
          <Link
            to='/docs'
            hash={hash}
            className='text-muted-foreground text-xs underline underline-offset-4'
          >
            #{hash}
          </Link>
        </div>
        <HookCode title={`${name}.ts`} code={script} />
        <details>
          <summary className='mb-2 cursor-pointer font-medium'>
            {t('Input')}
          </summary>
          <HookCode
            title={`${name}.json`}
            code={JSON.stringify(input, null, 2)}
          />
        </details>
        <p>
          <strong className='block'>{t('Expected result')}</strong>
          {note}
        </p>
        {name === 'media' && (
          <HookCode title='tool-result.ts' code={toolImages} />
        )}
      </div>
    </details>
  )
}

export function HookLifecycleGuide() {
  const { t } = useTranslation()
  return (
    <HookSection id='hooks-examples' title={t('hooksGuide.learn.lifecycle')}>
      <p>
        <Trans
          t={t}
          i18nKey='hooksGuide.learn.admin'
          components={{
            page: (
              <Link
                to='/system-settings/hooks/$section'
                params={{ section: 'scripts' }}
                className='text-primary underline underline-offset-4'
              />
            ),
          }}
        />
      </p>
      <p>{t('hooksGuide.learn.decide')}</p>
      <HookStage title={t('hooksGuide.learn.inbound')}>
        <div className='divide-y rounded-lg border'>
          <LifecycleExample
            name='context'
            note={t('hooksGuide.learn.contextNote')}
          />
          <LifecycleExample
            name='toolPolicy'
            note={t('hooksGuide.learn.toolPolicyNote')}
          />
          <LifecycleExample
            name='toolResult'
            note={t('hooksGuide.learn.toolResultNote')}
          />
          <LifecycleExample
            name='media'
            note={t('hooksGuide.learn.mediaNote')}
          />
          <LifecycleExample
            name='sampling'
            note={t('hooksGuide.learn.samplingNote')}
          />
          <LifecycleExample
            name='routing'
            note={t('hooksGuide.learn.routingNote')}
          />
        </div>
      </HookStage>
      <HookStage title={t('hooksGuide.learn.attempt')}>
        <div className='divide-y rounded-lg border'>
          <LifecycleExample
            name='imageEviction'
            note={t('hooksGuide.learn.evictNote')}
          />
          <LifecycleExample
            name='imageCompression'
            note={t('hooksGuide.learn.compressNote')}
          />
          <LifecycleExample
            name='reasoning'
            note={t('hooksGuide.learn.reasoningNote')}
          />
        </div>
      </HookStage>
      <HookStage title={t('hooksGuide.learn.output')}>
        <div className='divide-y rounded-lg border'>
          <LifecycleExample
            name='retry'
            note={t('hooksGuide.learn.retryNote')}
          />
          <LifecycleExample
            name='streamFrame'
            note={t('hooksGuide.learn.streamNote')}
          />
          <LifecycleExample
            name='finish'
            note={t('hooksGuide.learn.finishNote')}
          />
        </div>
      </HookStage>
      <HookStage title={t('hooksGuide.learn.binding')}>
        <p>{t('hooksGuide.learn.preview')}</p>
        <p>{t('hooksGuide.learn.mode')}</p>
        <p>{t('hooksGuide.learn.error')}</p>
      </HookStage>
    </HookSection>
  )
}
