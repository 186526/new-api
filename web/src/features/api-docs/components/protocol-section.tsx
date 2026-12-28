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
import type { TFunction } from 'i18next'
import { ChevronDownIcon } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Badge } from '@/components/ui/badge'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'

import {
  CLIENT_ROUTES,
  type ApiProtocolDoc,
  type ApiProtocolGroupId,
  type ApiProtocolId,
} from '../constants'
import { useSectionHighlight } from '../lib/command-index'
import {
  clientRouteLabel,
  endpointDescription,
  protocolAuth,
  protocolNote,
  protocolSummary,
  protocolTitle,
} from '../lib/copy'
import { resolveEndpointPath, withModelInPath } from '../lib/models'
import { EndpointSamples } from './endpoint-samples'
import { EndpointTable } from './endpoint-table'

type ProtocolSectionProps = {
  protocol: ApiProtocolDoc
  baseUrl: string
  model: string
  alphaSearchModel?: string
  supportedEndpoint: Record<string, { path?: string }> | undefined
  /** Extra content rendered after the endpoint table, before the samples. */
  children?: ReactNode
}

const GROUP_BADGE_CLASS: Record<ApiProtocolGroupId, string> = {
  model: 'border-success/40 bg-success/10 text-success',
  tools: 'border-warning/40 bg-warning/10 text-warning',
  service: 'border-info/40 bg-info/10 text-info',
}

/** Which family the protocol belongs to, and the colour that says so. */
function groupBadgeText(t: TFunction, group: ApiProtocolGroupId): string {
  switch (group) {
    case 'model':
      return t('apiDocs.badge.sdk', {
        defaultValue: 'Speaks an SDK wire format',
      })
    case 'tools':
      return t('apiDocs.badge.gateway', {
        defaultValue: 'Only this gateway serves it',
      })
    case 'service':
      return t('apiDocs.badge.service', {
        defaultValue: 'Long-running protocol service',
      })
  }
}

/** When a reader should pick this protocol over another one. */
function protocolWhenToUse(t: TFunction, id: ApiProtocolId): string {
  switch (id) {
    case 'files-batches':
      return t('Upload batch.jsonl, submit a batch and download the results.')
    case 'openai-chat':
      return t('apiDocs.protocol.openaiChat.whenToUse', {
        defaultValue:
          'Your client speaks chat completions and you want it to keep working unchanged.',
      })
    case 'openai-responses':
      return t('apiDocs.protocol.openaiResponses.whenToUse', {
        defaultValue:
          'Your client reads the answer from the output array, or keeps a long conversation by storing the compacted form.',
      })
    case 'anthropic':
      return t('apiDocs.protocol.anthropic.whenToUse', {
        defaultValue:
          'You run Claude Code or an Anthropic SDK client and only the address changes.',
      })
    case 'gemini':
      return t('apiDocs.protocol.gemini.whenToUse', {
        defaultValue:
          'You use the Google GenAI SDK or call generateContent directly.',
      })
    case 'systemone':
      return t('apiDocs.protocol.systemone.whenToUse', {
        defaultValue:
          'You need a typed answer — a label, a choice or a score — instead of free text.',
      })
    case 'moonshot-service':
      return t('apiDocs.protocol.moonshotService.whenToUse', {
        defaultValue:
          'You run Kimi Code and need its search and fetch calls answered.',
      })
    case 'deepseek-tools':
      return t('apiDocs.protocol.deepseekTools.whenToUse', {
        defaultValue:
          'Your client calls the tools contract directly, or Codex needs a standalone search endpoint.',
      })
    case 'mcp':
      return t('apiDocs.protocol.mcp.whenToUse', {
        defaultValue:
          'Connect an MCP client to search, fetch pages and review tool calls.',
      })
  }
}

/**
 * What a client reads back from the protocol's first endpoint. The bodies are
 * the fields the runnable examples above already read, so the preview never
 * promises a shape the samples contradict.
 */
function responsePreview(protocol: ApiProtocolDoc): string {
  const replies: Record<ApiProtocolId, string> = {
    'files-batches': JSON.stringify({ object: 'list', data: [] }, null, 2),
    'openai-chat': JSON.stringify(
      {
        id: 'chatcmpl-8f2c1d',
        object: 'chat.completion',
        choices: [
          {
            index: 0,
            message: { role: 'assistant', content: 'Hi, glad to meet you.' },
            finish_reason: 'stop',
          },
        ],
        usage: { prompt_tokens: 9, completion_tokens: 7, total_tokens: 16 },
      },
      null,
      2
    ),
    'openai-responses': JSON.stringify(
      {
        id: 'resp_8f2c1d',
        object: 'response',
        status: 'completed',
        model: 'gpt-6-luna',
        output: [
          {
            type: 'message',
            id: 'msg_8f2c1d',
            role: 'assistant',
            content: [{ type: 'output_text', text: 'Hi, glad to meet you.' }],
          },
        ],
        usage: { input_tokens: 9, output_tokens: 7, total_tokens: 16 },
      },
      null,
      2
    ),
    anthropic: JSON.stringify(
      {
        id: 'msg_8f2c1d',
        type: 'message',
        role: 'assistant',
        content: [{ type: 'text', text: 'Hi, glad to meet you.' }],
        stop_reason: 'end_turn',
      },
      null,
      2
    ),
    gemini: JSON.stringify(
      {
        candidates: [
          {
            content: {
              role: 'model',
              parts: [{ text: 'Hi, glad to meet you.' }],
            },
            finishReason: 'STOP',
          },
        ],
      },
      null,
      2
    ),
    systemone: JSON.stringify(
      {
        model: 'jev-latest',
        answers: {
          // One answer per question name the request asked, and each names its
          // own type: a `noul` carries the probability itself, a `choice` the
          // label it picked, a `score` the level index.
          verdict: {
            type: 'choice',
            choice: 'lossy',
            confidence: 0.86,
            probabilities: { lossy: 0.86, reliable: 0.14 },
          },
          quality: {
            type: 'score',
            score: 2,
            confidence: 0.74,
            probabilities: { '0': 0.04, '1': 0.22, '2': 0.74 },
          },
        },
        usage: { input_tokens: 274, output_tokens: 20 },
      },
      null,
      2
    ),
    'moonshot-service': JSON.stringify(
      {
        search_results: [
          {
            title: 'BIRD routing daemon configuration',
            url: 'https://example.com/bird',
            snippet: 'A BIRD configuration starts with a router id.',
            date: null,
          },
        ],
      },
      null,
      2
    ),
    'deepseek-tools': JSON.stringify(
      {
        results: [
          {
            title: 'BIRD routing daemon configuration',
            url: 'https://example.com/bird',
            snippet: 'A BIRD configuration starts with a router id.',
          },
        ],
      },
      null,
      2
    ),
    mcp: JSON.stringify(
      {
        jsonrpc: '2.0',
        id: 2,
        result: {
          tools: [
            { name: 'web_search' },
            { name: 'web_fetch' },
            { name: 'safeguard_classifier' },
          ],
        },
      },
      null,
      2
    ),
  }
  return replies[protocol.id]
}

/** One label and value of the metadata strip. */
function MetaField(props: {
  label: string
  children: ReactNode
  className?: string
}) {
  return (
    <div className={props.className}>
      <dt className='text-muted-foreground text-xs'>{props.label}</dt>
      <dd className='mt-1 text-sm wrap-anywhere'>{props.children}</dd>
    </div>
  )
}

/**
 * One protocol's section in four blocks: what it is and when to reach for it,
 * the facts needed to connect, the endpoint matrix, and runnable examples with
 * the answer to expect. The section keeps its id as the page anchor.
 */
export function ProtocolSection(props: ProtocolSectionProps) {
  const { t } = useTranslation()
  const highlighted = useSectionHighlight(props.protocol.id)

  const endpoints = props.protocol.endpoints.map((endpoint) => ({
    ...endpoint,
    path: withModelInPath(
      resolveEndpointPath(
        endpoint.path,
        endpoint.endpointType,
        props.supportedEndpoint
      ),
      props.model
    ),
    description: endpointDescription(t, endpoint.id),
  }))

  const note = protocolNote(t, props.protocol.id)
  const headingId = `${props.protocol.id}-heading`
  const groupBadgeClass = GROUP_BADGE_CLASS[props.protocol.group]
  const streaming = props.protocol.endpoints.some(
    (endpoint) => endpoint.stream === 'sse'
  )
  const compatibleClients = CLIENT_ROUTES.filter((route) =>
    route.protocols.includes(props.protocol.id)
  )
  const isFallbackModel = props.model === props.protocol.fallbackModel
  const firstEndpoint = endpoints[0]

  return (
    <section
      id={props.protocol.id}
      aria-labelledby={headingId}
      tabIndex={-1}
      data-highlighted={highlighted ? 'true' : undefined}
      className={`flex min-w-0 scroll-mt-24 flex-col gap-5 border-b pb-10 outline-2 outline-offset-4 transition-[outline-color] duration-300 last:border-b-0 last:pb-0 ${
        highlighted ? 'outline-warning/60' : 'outline-transparent'
      }`}
    >
      <header className='flex min-w-0 flex-col gap-3'>
        <div className='flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2'>
          <h3
            id={headingId}
            className='min-w-0 text-2xl font-semibold tracking-tight'
          >
            {protocolTitle(t, props.protocol.id)}
          </h3>
          <CopyButton
            value={
              typeof window === 'undefined'
                ? `#${props.protocol.id}`
                : `${window.location.origin}/docs#${props.protocol.id}`
            }
            aria-label={t('apiDocs.anchor.copy', {
              defaultValue: 'Copy the link to this protocol',
            })}
            tooltip={t('apiDocs.anchor.copy', {
              defaultValue: 'Copy the link to this protocol',
            })}
            successTooltip={t('apiDocs.anchor.copied', {
              defaultValue: 'Link copied',
            })}
            className='text-muted-foreground hover:text-foreground size-6'
            iconClassName='size-3.5'
          />
          <span className='flex flex-wrap items-center gap-1.5'>
            <Badge variant='outline' className={groupBadgeClass}>
              {groupBadgeText(t, props.protocol.group)}
            </Badge>
            <Badge variant='outline'>
              {streaming
                ? t('apiDocs.badge.streaming', {
                    defaultValue: 'Streams tokens',
                  })
                : t('apiDocs.badge.oneShot', {
                    defaultValue: 'One response body',
                  })}
            </Badge>
          </span>
        </div>
        <p className='text-muted-foreground max-w-3xl text-sm leading-relaxed'>
          {protocolSummary(t, props.protocol.id)}
        </p>
        <p className='max-w-3xl border-s-2 border-dashed ps-3 text-sm leading-relaxed'>
          <span className='text-muted-foreground'>
            {t('apiDocs.protocol.whenToUse', { defaultValue: 'Reach for it' })}
            {' · '}
          </span>
          {protocolWhenToUse(t, props.protocol.id)}
        </p>
      </header>

      <dl className='bg-muted/30 grid min-w-0 gap-x-6 gap-y-4 rounded-lg border p-4 text-sm sm:grid-cols-2 xl:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)]'>
        <MetaField
          label={t('apiDocs.field.baseUrl', { defaultValue: 'Base URL' })}
        >
          <span className='flex min-w-0 items-center gap-1'>
            <code className='font-mono text-[13px] wrap-anywhere'>
              {props.baseUrl}
            </code>
            <CopyButton
              value={props.baseUrl}
              aria-label={t('apiDocs.meta.copyBaseUrl', {
                defaultValue: 'Copy base URL',
              })}
              className='size-6'
              iconClassName='size-3.5'
            />
          </span>
        </MetaField>
        <MetaField
          label={t('apiDocs.field.auth', { defaultValue: 'Authentication' })}
        >
          {protocolAuth(t, props.protocol.id)}
        </MetaField>
        {props.model ? (
          <MetaField
            label={t('apiDocs.field.model', { defaultValue: 'Example model' })}
          >
            <span className='flex min-w-0 flex-wrap items-center gap-1.5'>
              <code className='font-mono text-[13px] wrap-anywhere'>
                {props.model}
              </code>
              <Badge
                variant='outline'
                className={
                  isFallbackModel
                    ? 'border-warning/40 bg-warning/10 text-warning'
                    : 'border-success/40 bg-success/10 text-success'
                }
              >
                {isFallbackModel
                  ? t('apiDocs.meta.fallback', {
                      defaultValue: 'Documented name',
                    })
                  : t('apiDocs.meta.live', {
                      defaultValue: 'Offered by this site',
                    })}
              </Badge>
            </span>
          </MetaField>
        ) : null}
        <MetaField
          label={t('apiDocs.meta.clients', {
            defaultValue: 'Compatible clients',
          })}
        >
          {compatibleClients.length > 0
            ? compatibleClients
                .map((route) => clientRouteLabel(t, route.id))
                .join(' · ')
            : t('apiDocs.meta.noClient', {
                defaultValue: 'No client ships this format; call it over HTTP',
              })}
        </MetaField>
      </dl>

      {note && (
        <p className='text-muted-foreground border-border border-s-2 ps-3 text-sm leading-relaxed'>
          {note}
        </p>
      )}

      <EndpointTable rows={endpoints} labelledBy={headingId} />
      {props.children}

      <div className='flex min-w-0 flex-col gap-5'>
        {endpoints.map((endpoint) => (
          <EndpointSamples
            key={endpoint.id}
            baseUrl={props.baseUrl}
            endpointId={endpoint.id}
            websocket={endpoint.stream === 'ws'}
            method={endpoint.method}
            model={
              endpoint.id === 'alpha-search'
                ? (props.alphaSearchModel ?? 'YOUR_ALPHA_SEARCH_MODEL')
                : props.model
            }
            path={endpoint.path}
          />
        ))}
      </div>

      {firstEndpoint && (
        <Collapsible defaultOpen={false} className='min-w-0'>
          <CollapsibleTrigger className='text-muted-foreground hover:text-foreground focus-visible:outline-ring group flex w-fit items-center gap-1.5 rounded text-xs leading-none transition-colors focus-visible:outline-2 focus-visible:-outline-offset-2'>
            <ChevronDownIcon className='size-3.5 -rotate-90 transition-transform group-data-[panel-open]:rotate-0' />
            {t('apiDocs.response.show', {
              defaultValue: 'Show the expected response',
            })}
          </CollapsibleTrigger>
          <CollapsibleContent className='pt-2'>
            <figure className='min-w-0'>
              <figcaption className='text-muted-foreground mb-1 flex min-w-0 flex-wrap items-center gap-x-2 font-mono text-xs'>
                <code className='wrap-anywhere'>
                  {firstEndpoint.method} {firstEndpoint.path}
                </code>
                <span>
                  {t('apiDocs.response.status', { defaultValue: '200 OK' })}
                </span>
              </figcaption>
              <pre
                tabIndex={0}
                role='region'
                aria-label={t('apiDocs.response.title', {
                  defaultValue: 'Example response',
                })}
                className='bg-muted/40 focus-visible:outline-ring min-w-0 overflow-x-auto rounded-md px-3 py-2 font-mono text-xs leading-6 focus-visible:outline-2 focus-visible:-outline-offset-2'
              >
                <code>{responsePreview(props.protocol)}</code>
              </pre>
            </figure>
          </CollapsibleContent>
        </Collapsible>
      )}
    </section>
  )
}
