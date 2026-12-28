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
import { ArrowLeftIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'

import { HookCode } from './hook-code'
import { HookContractSection } from './hook-contract-section'
import { HookLimitsTable } from './hook-limits-table'
import { PolicyExamples, PlaygroundNote } from './hook-policy'
import { HookSection } from './hook-section'
import { HookInfoTable, HookTroubleshootingTable } from './hook-tables'
import { HookUtilities } from './hook-utilities'

/** The standalone gateway Hook guide, linked from the protocol docs. */
export function HooksGuide(props: { embedded?: boolean } = {}) {
  const { t } = useTranslation()
  const embedded = Boolean(props.embedded)

  return (
    <div
      className={
        embedded
          ? 'flex min-w-0 scroll-mt-24 flex-col gap-10'
          : 'mx-auto w-full max-w-4xl px-4 pt-24 pb-16 sm:px-6 lg:px-8'
      }
    >
      {!embedded && (
        <Link
          to='/docs'
          className='text-muted-foreground hover:text-foreground inline-flex items-center gap-1 text-sm'
        >
          <ArrowLeftIcon aria-hidden='true' className='size-4' />
          {t('apiDocs.nav.back', { defaultValue: 'Back to API reference' })}
        </Link>
      )}

      <header
        className={
          embedded
            ? 'flex scroll-mt-24 flex-col gap-3 border-b pb-8 outline-none'
            : 'mt-6 flex flex-col gap-3 border-b pb-8'
        }
        id={embedded ? 'hooks' : undefined}
        tabIndex={embedded ? -1 : undefined}
      >
        <div className='flex flex-wrap items-center gap-2'>
          <h2
            className={
              embedded
                ? 'text-xl font-semibold tracking-tight'
                : 'text-3xl leading-tight font-semibold tracking-tight'
            }
          >
            {t('hooksGuide.title', { defaultValue: 'Gateway Hook guide' })}
          </h2>
          <Badge variant='secondary'>
            {t('apiDocs.nav.gateway', { defaultValue: 'Gateway' })}
          </Badge>
        </div>
        <p className='text-muted-foreground max-w-2xl text-sm leading-relaxed'>
          {t('hooksGuide.subtitle', {
            defaultValue:
              'Write TypeScript rules for gateway Hook scripts. Each event runs matching rules once, in order.',
          })}
        </p>
      </header>

      <div className='flex flex-col gap-10 text-sm leading-relaxed'>
        <OverviewSection />
        <PermissionsSection />
        <OrderSection />
        <CoverageSection />
        <LimitsSection />
        <HookContractSection />
        <PolicySection />
        <UtilitiesSection />
        <PlaygroundSection />
        <TroubleshootingSection />
      </div>
    </div>
  )
}

function OverviewSection() {
  const { t } = useTranslation()
  return (
    <HookSection
      id='overview'
      title={t('hooksGuide.overview.title', {
        defaultValue: 'Where a script runs',
      })}
    >
      <p className='text-muted-foreground'>
        {t('hooksGuide.overview.body', {
          defaultValue:
            'A script can read a request, change it, refuse it, answer it itself, or inspect the answer on its way back.',
        })}
      </p>
      <p className='text-muted-foreground'>
        {t('hooksGuide.overview.adminEntry', {
          defaultValue:
            'Administrators turn on user scripts at Console → Admin → Gateway Hook → User Hook. Leave Allowed groups empty to admit every group. The same page opens from Console → Admin → System Settings → Gateway Hook → User Hook.',
        })}
      </p>
      <p className='text-muted-foreground'>
        {t('hooksGuide.overview.userPage', {
          defaultValue:
            'Users create scripts at Console → General → User Hook. A Gateway script takes effect only after it is selected and enabled on an API key under API Keys. A Redaction script is selected under Hook script for extra matches in the key redaction settings.',
        })}
      </p>
      <p className='text-muted-foreground'>
        {t('hooksGuide.overview.modelSettings', {
          defaultValue:
            'Administrators edit the global script at Console → Admin → Gateway Hook → Hook scripts. Reasoning tail models, text tool-call recovery, stream repeat detection and the local fetch user agent remain under Console → Admin → System Settings → Models → Model request handling.',
        })}
      </p>
      <HookCode
        title='hook.ts'
        code={`request.on({family: 'conversation', model: 'gpt-6.3-astra'})
  .where((_, ctx) => {
    const usage = ctx.session?.usage
    return usage !== undefined && (usage.costUsd >= 5 || usage.totalTokens >= 500_000)
  })
  .addHook(it => { it.model = 'deepseek-v4.1-flash' })`}
      />
      <p className='text-muted-foreground'>
        {t('hooksGuide.overview.editorSetup', {
          defaultValue:
            'An administrator script is stored as a rule script in fields[].script of global.hookjs, and the save API compiles a rule before it stores it. The editor contains Monaco with types.global.d.ts and types.user.d.ts, so the rules do not require a hook.ts file on disk.',
        })}
      </p>
      <p>{t('hooksGuide.session')}</p>
    </HookSection>
  )
}

function PermissionsSection() {
  const { t } = useTranslation()
  const rows: [string, string, string][] = [
    ['Body rewrite', 'Yes', 'Yes'],
    ['Request headers', 'Yes', 'No; a user rewrite is ignored'],
    ['Response headers', 'X-Hook-* only', 'X-Hook-* only'],
    ['ctx.tools.search', 'Yes', 'allow_search'],
    ['ctx.tools.fetch', 'Yes', 'allow_fetch'],
    ['ctx.tools.safeguard', 'Yes', 'allow_safeguard'],
    ['Model rewrite', 'Yes', 'Only with allow_model_rewrite'],
    ['Answer directly (respond)', 'Yes', 'Only with allow_respond'],
    [
      'prefer_model / prefer_group',
      'Yes',
      'Only models the key or group may use',
    ],
    ['hookUtils.hmac_sha256 and hookUtils.uuid', 'Yes', 'No'],
    [
      'upstream_request / upstream_error',
      'Yes',
      'No; channel-bound scripts only',
    ],
    ['channel_tags / exclude_channels', 'Yes', 'Only with allow_routing_hints'],
    ['Observation tags', 'Yes', 'No'],
  ]
  return (
    <HookSection
      id='permissions'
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
    </HookSection>
  )
}

function OrderSection() {
  const { t } = useTranslation()
  return (
    <HookSection
      id='order'
      title={t('hooksGuide.order.title', { defaultValue: 'Run order' })}
    >
      <p className='text-muted-foreground'>
        {t('hooksGuide.order.body', {
          defaultValue:
            'On the way in, the user script runs first and the administrator script runs last, so an administrator rule always sees what a user script produced. On the way back the order reverses. Redaction merges every span; a span matched by a built-in credential rule is never restored.',
        })}
      </p>
    </HookSection>
  )
}

function CoverageSection() {
  const { t } = useTranslation()
  return (
    <HookSection
      id='coverage'
      title={t('hooksGuide.coverage.title', {
        defaultValue: 'Which routes run Hook scripts',
      })}
    >
      <p className='text-muted-foreground'>
        {t('hooksGuide.coverage.body', {
          defaultValue:
            'Match requests by family, operation or protocol. Model changes are checked before routing and pricing.',
        })}
      </p>
    </HookSection>
  )
}

function LimitsSection() {
  const { t } = useTranslation()
  return (
    <HookSection
      id='limits'
      title={t('hooksGuide.limits.title', {
        defaultValue: 'Syntax and limits',
      })}
    >
      <p className='text-muted-foreground'>
        {t('hooksGuide.limits.body', {
          defaultValue:
            'QuickJS runs ES2020. Only request handlers can use ctx.tools. Each invocation allows three calls within 15 seconds and 64 KiB per result.',
        })}
      </p>
      <HookInfoTable />
      <HookLimitsTable />
    </HookSection>
  )
}

function PolicySection() {
  const { t } = useTranslation()
  return (
    <HookSection
      id='policy'
      title={t('hooksGuide.policy.title', {
        defaultValue: 'Per-request policy',
      })}
    >
      <PolicyExamples />
    </HookSection>
  )
}

function UtilitiesSection() {
  const { t } = useTranslation()
  return (
    <HookSection
      id='utilities'
      title={t('hooksGuide.utils.title', {
        defaultValue: 'Helpers and configuration',
      })}
    >
      <HookUtilities />
    </HookSection>
  )
}

function PlaygroundSection() {
  const { t } = useTranslation()
  return (
    <HookSection
      id='playground'
      title={t('hooksGuide.playground.title', {
        defaultValue: 'Trying a temporary Hook in the Playground',
      })}
    >
      <PlaygroundNote />
    </HookSection>
  )
}

function TroubleshootingSection() {
  const { t } = useTranslation()
  return (
    <HookSection
      id='troubleshooting'
      title={t('hooksGuide.trouble.title', {
        defaultValue: 'When a script does not behave',
      })}
    >
      <HookTroubleshootingTable />
    </HookSection>
  )
}
