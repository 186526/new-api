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

import { SAMPLE_HOOK_BODY } from '@/features/user-hooks/lib/schema'

import { HookCode } from './hook-code'
import { HookContractSection } from './hook-contract-section'
import { HookLifecycleGuide } from './hook-lifecycle-guide'
import { HookLimitsTable } from './hook-limits-table'
import { PermissionsSection } from './hook-permissions'
import { PlaygroundNote } from './hook-policy'
import { HookSection, HookStage } from './hook-section'
import { HookInfoTable, HookTroubleshootingTable } from './hook-tables'
import { HookUtilities } from './hook-utilities'

const linkStyle = 'text-primary underline underline-offset-4 hover:no-underline'

export function HooksGuide() {
  const { t } = useTranslation()
  const chapters = [
    ['hooks-start', t('hooksGuide.learn.start')],
    ['hooks-examples', t('hooksGuide.learn.lifecycle')],
    ['hooks-events', t('hooksGuide.learn.events')],
    ['hooks-reference', t('hooksGuide.learn.reference')],
    ['hooks-debugging', t('hooksGuide.learn.trouble')],
  ]
  return (
    <article className='flex min-w-0 flex-col gap-10 text-sm leading-relaxed max-sm:[&_pre]:wrap-anywhere max-sm:[&_pre]:whitespace-pre-wrap'>
      <header
        id='hooks'
        tabIndex={-1}
        className='flex scroll-mt-24 flex-col gap-3 outline-none'
      >
        <h2 className='text-xl font-semibold tracking-tight'>
          {t('hooksGuide.title', { defaultValue: 'Gateway Hook guide' })}
        </h2>
        <p className='max-w-2xl'>{t('hooksGuide.learn.intro')}</p>
        <nav aria-label={t('hooksGuide.learn.toc')} className='border-s-2 ps-4'>
          <p className='mb-1 font-medium'>{t('hooksGuide.learn.toc')}</p>
          <ul className='flex flex-wrap gap-x-5 gap-y-2'>
            {chapters.map(([hash, label]) => (
              <li key={hash}>
                <Link to='/docs' hash={hash} className={linkStyle}>
                  {label}
                </Link>
              </li>
            ))}
          </ul>
        </nav>
      </header>
      <QuickStart />
      <HookLifecycleGuide />
      <HookContractSection />
      <Reference />
      <HookSection id='hooks-debugging' title={t('hooksGuide.learn.trouble')}>
        <p>{t('hooksGuide.learn.debug')}</p>
        <p>{t('hooksGuide.learn.failure')}</p>
        <HookStage title={t('hooksGuide.learn.events')}>
          <HookTroubleshootingTable />
        </HookStage>
      </HookSection>
    </article>
  )
}

function QuickStart() {
  const { t } = useTranslation()
  return (
    <HookSection id='hooks-start' title={t('hooksGuide.learn.start')}>
      <ol className='list-decimal space-y-5 ps-5 marker:font-semibold'>
        <li className='ps-1 [&>*+*]:mt-3!'>
          <p>
            <Trans
              t={t}
              i18nKey='hooksGuide.learn.create'
              components={{
                page: <Link className={linkStyle} to='/user-hooks' />,
              }}
            />
          </p>
          <HookCode
            title='request.ts'
            code={`request.on({ family: 'conversation' })
  .where(it => it.temperature === undefined)
  .addHook(it => {
    it.temperature = 0.2
  })`}
          />
        </li>
        <li className='ps-1 [&>*+*]:mt-3!'>
          <p>{t('hooksGuide.learn.test')}</p>
          <HookCode title='request.json' code={SAMPLE_HOOK_BODY} />
          <p className='bg-muted/50 rounded-md border p-3'>
            <strong className='block'>{t('Expected result')}</strong>
            {t('hooksGuide.learn.expect')}
          </p>
        </li>
        <li className='ps-1'>
          <Trans
            t={t}
            i18nKey='hooksGuide.learn.activate'
            components={{ page: <Link className={linkStyle} to='/keys' /> }}
          />
        </li>
      </ol>
      <HookStage
        title={t('hooksGuide.overview.title', {
          defaultValue: 'Where a script runs',
        })}
      >
        <p>{t('hooksGuide.learn.grammar')}</p>
        <p>{t('hooksGuide.order.body')}</p>
        <p>{t('hooksGuide.overview.adminEntry')}</p>
      </HookStage>
    </HookSection>
  )
}

function Reference() {
  const { t } = useTranslation()
  return (
    <HookSection id='hooks-reference' title={t('hooksGuide.learn.reference')}>
      <div className='flex flex-wrap gap-x-5 gap-y-2'>
        {['types.user.d.ts', 'types.global.d.ts'].map((file) => (
          <a className={linkStyle} href={`/hookjs/${file}`} key={file} download>
            {file}
          </a>
        ))}
      </div>
      <HookStage title='ctx.request'>
        <p>{t('hooksGuide.coverage.body')}</p>
        <p>{t('hooksGuide.session')}</p>
        <HookInfoTable />
      </HookStage>
      <PermissionsSection />
      <HookStage title={t('hooksGuide.utils.title')}>
        <HookUtilities />
      </HookStage>
      <HookStage title={t('hooksGuide.learn.limits')}>
        <p>{t('hooksGuide.limits.body')}</p>
        <p>{t('hooksGuide.learn.defaults')}</p>
        <HookLimitsTable />
      </HookStage>
      <HookStage title={t('hooksGuide.playground.title')}>
        <PlaygroundNote />
      </HookStage>
    </HookSection>
  )
}
