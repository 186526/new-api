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
import { createLink } from '@tanstack/react-router'
import { ChevronDownIcon } from 'lucide-react'
import { type ComponentProps, type ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

import {
  API_KEY_ENV,
  QUICK_START_ENTRIES,
  QUICK_START_ENTRY_PROTOCOL,
  fallbackModelOf,
  type ApiQuickStartEntry,
} from '../constants'
import {
  protocolTitle,
  quickStartEntryLabel,
  quickStartStepBody,
  quickStartStepTitle,
} from '../lib/copy'
import {
  buildEndpointSample,
  buildQuickStartReply,
  buildQuickStartSample,
} from '../lib/samples'
import { DocsCode } from './docs-code'

const KeysLink = createLink(function KeysAnchor(props: ComponentProps<'a'>) {
  return <a {...props} />
})

type QuickStartProps = {
  baseUrl: string
  /** Model per protocol; a missing one falls back to the documented name. */
  modelsByProtocol?: Record<string, string>
}

function StepHeading(props: { id: string; step: number; children: ReactNode }) {
  return (
    <h2
      id={props.id}
      className='flex items-center gap-2 text-sm font-semibold tracking-tight'
    >
      <span
        aria-hidden='true'
        className='bg-muted text-muted-foreground flex size-5 shrink-0 items-center justify-center rounded-full font-mono text-[11px]'
      >
        {props.step}
      </span>
      {props.children}
    </h2>
  )
}

/**
 * The page's opening path: set a key, pick the client the reader already runs,
 * send one real message and see what comes back. `GET /v1/models` is left at the
 * bottom as the check to run when a step fails.
 */
export function QuickStart(props: QuickStartProps) {
  const { t } = useTranslation()
  const [entry, setEntry] = useState<ApiQuickStartEntry>('curl')

  const modelOf = (protocolId: keyof typeof QUICK_START_ENTRY_PROTOCOL) =>
    props.modelsByProtocol?.[QUICK_START_ENTRY_PROTOCOL[protocolId]] ??
    fallbackModelOf(QUICK_START_ENTRY_PROTOCOL[protocolId])

  const contextOf = (candidate: ApiQuickStartEntry) => ({
    baseUrl: props.baseUrl,
    apiKeyEnv: API_KEY_ENV,
    model: modelOf(candidate),
    path: '',
  })

  const connectionCheck = buildEndpointSample('models', 'curl', {
    ...contextOf('curl'),
    model: '',
    path: '/v1/models',
  })

  return (
    <Tabs
      value={entry}
      onValueChange={(value) => setEntry(value as ApiQuickStartEntry)}
      className='min-w-0'
    >
      <section
        aria-labelledby='quick-start-credentials'
        className='flex min-w-0 flex-col gap-2'
      >
        <StepHeading id='quick-start-credentials' step={1}>
          {quickStartStepTitle(t, 'credentials')}
        </StepHeading>
        <p className='text-muted-foreground text-xs leading-relaxed'>
          {quickStartStepBody(t, 'credentials')}
        </p>
        <div className='border-border flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 border-b pb-2'>
          <span className='text-muted-foreground text-sm'>
            {t('apiDocs.field.baseUrl', { defaultValue: 'Base URL' })}
          </span>
          <code className='min-w-0 flex-1 basis-36 font-mono text-[13px] wrap-anywhere'>
            {props.baseUrl}
          </code>
          <CopyButton
            value={props.baseUrl}
            aria-label={t('apiDocs.quickStart.copyBaseUrl', {
              defaultValue: 'Copy base URL',
            })}
          />
        </div>
        <div className='flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs'>
          <code className='bg-muted/60 rounded px-1.5 py-0.5 font-mono text-[13px] wrap-anywhere'>
            export {API_KEY_ENV}="sk-…"
          </code>
          <KeysLink
            to='/keys'
            className='focus-visible:outline-ring text-muted-foreground hover:text-foreground rounded underline underline-offset-4 focus-visible:outline-2 focus-visible:-outline-offset-2'
          >
            {t('apiDocs.quickStart.step.credentials.openKeys', {
              defaultValue: 'Create a key',
            })}
          </KeysLink>
        </div>
      </section>

      <section
        aria-labelledby='quick-start-entry'
        className='flex min-w-0 flex-col gap-2 border-t pt-3'
      >
        <StepHeading id='quick-start-entry' step={2}>
          {quickStartStepTitle(t, 'entry')}
        </StepHeading>
        <p className='text-muted-foreground text-xs leading-relaxed'>
          {quickStartStepBody(t, 'entry')}
        </p>
        <TabsList
          aria-label={t('apiDocs.quickStart.entryListLabel', {
            defaultValue: 'Client entry points',
          })}
          className='w-fit flex-wrap group-data-horizontal/tabs:h-auto'
        >
          {QUICK_START_ENTRIES.map((candidate) => (
            <TabsTrigger key={candidate} value={candidate}>
              {quickStartEntryLabel(t, candidate)}
            </TabsTrigger>
          ))}
        </TabsList>
        <p className='text-muted-foreground text-xs leading-relaxed'>
          {t('apiDocs.quickStart.step.entry.speaks', {
            defaultValue: 'This tab sends {{protocol}}.',
            protocol: protocolTitle(t, QUICK_START_ENTRY_PROTOCOL[entry]),
          })}
        </p>
      </section>

      <section
        aria-labelledby='quick-start-message'
        className='flex min-w-0 flex-col gap-2 border-t pt-3'
      >
        <StepHeading id='quick-start-message' step={3}>
          {quickStartStepTitle(t, 'message')}
        </StepHeading>
        <p className='text-muted-foreground text-xs leading-relaxed'>
          {quickStartStepBody(t, 'message')}
        </p>
        {QUICK_START_ENTRIES.map((candidate) => {
          const label = quickStartEntryLabel(t, candidate)
          return (
            <TabsContent
              key={candidate}
              value={candidate}
              className='flex min-w-0 flex-col gap-2'
            >
              <DocsCode
                code={buildQuickStartSample(candidate, contextOf(candidate))}
                title={label}
                copyLabel={t('apiDocs.quickStart.copyEntry', {
                  defaultValue: 'Copy {{entry}} request',
                  entry: label,
                })}
              />
              <Collapsible defaultOpen={false}>
                <CollapsibleTrigger className='text-muted-foreground hover:text-foreground focus-visible:outline-ring group flex w-fit items-center gap-1.5 rounded text-xs leading-none transition-colors focus-visible:outline-2 focus-visible:-outline-offset-2'>
                  <ChevronDownIcon className='size-3.5 -rotate-90 transition-transform group-data-[panel-open]:rotate-0' />
                  {t('apiDocs.quickStart.response', {
                    defaultValue: 'Show the expected response',
                  })}
                </CollapsibleTrigger>
                <CollapsibleContent className='pt-2'>
                  <pre className='bg-muted/40 focus-visible:outline-ring min-w-0 overflow-x-auto rounded-md px-3 py-2 font-mono text-xs leading-6 focus-visible:outline-2 focus-visible:-outline-offset-2'>
                    <code>
                      {buildQuickStartReply(candidate, contextOf(candidate))}
                    </code>
                  </pre>
                </CollapsibleContent>
              </Collapsible>
            </TabsContent>
          )
        })}
      </section>

      <div className='flex min-w-0 flex-col gap-2 border-t pt-3'>
        <h2
          id='quick-start-troubleshoot'
          className='text-sm font-semibold tracking-tight'
        >
          {t('apiDocs.quickStart.troubleshoot.title', {
            defaultValue: 'Check the connection',
          })}
        </h2>
        <p className='text-muted-foreground text-xs leading-relaxed'>
          {t('apiDocs.quickStart.troubleshoot.body', {
            defaultValue:
              'When a step fails, list the models your key can call. An error here names the problem.',
          })}
        </p>
        {connectionCheck && (
          <DocsCode
            code={connectionCheck}
            title={t('apiDocs.quickStart.troubleshoot.title', {
              defaultValue: 'Check the connection',
            })}
            copyLabel={t('apiDocs.quickStart.troubleshoot.copy', {
              defaultValue: 'Copy connection check',
            })}
          />
        )}
      </div>
    </Tabs>
  )
}
