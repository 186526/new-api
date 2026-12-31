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
import { useTranslation } from 'react-i18next'

import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

import { guideTitle } from '../lib/copy'
import {
  decisionEndpoints,
  decisionExamples,
  decisionHook,
} from '../lib/decision-examples'
import { DocsCode } from './docs-code'
import { HookSection } from './hook-section'

const chapterStyle =
  'text-primary underline underline-offset-4 hover:no-underline'
const providers = [
  ['OpenAI', 'https://developers.openai.com/api/docs/guides/decisions'],
  ['TypeSafe', 'https://api.typesafe.ai/openapi.json'],
  [
    'Cloudflare',
    'https://developers.cloudflare.com/workers-ai/concepts/decision-models/',
  ],
  [
    'Gemini',
    'https://aistudio.google.com/api-reference/decisions/create-decision',
  ],
  [
    'Vertex AI',
    'https://docs.cloud.google.com/gemini/platform/models/capabilities/decisions/developer-guide',
  ],
  ['Perplexity', 'https://docs.perplexity.ai/docs/decisions/decisions'],
  ['OpenRouter', 'https://openrouter.ai/docs/guides/features/decisions'],
  [
    'vLLM',
    'https://docs.vllm.ai/en/v0.35.0/models/structured_decisions_models/',
  ],
  ['Inception', 'https://docs.inceptionlabs.ai/capabilities/decisions'],
  ['Liquid', 'https://docs.liquid.ai/api/guides/decisions'],
  [
    'Microsoft Foundry',
    'https://learn.microsoft.com/en-us/azure/foundry/foundry-models/how-to/use-foundry-models-microsoft-decision',
  ],
  ['Baseten', 'https://docs.baseten.co/reference/inference-api/system-one'],
  ['SubQ', 'https://docs.subq.ai/endpoints/decisions-api/'],
  ['Fireworks', 'https://docs.fireworks.ai/api-reference/post-decisions'],
  [
    'NVIDIA Dynamo',
    'https://docs.nvidia.com/dynamo/dev/reference/api/decisions.md',
  ],
]

export function DecisionsGuide(props: { baseUrl: string }) {
  const { t } = useTranslation()
  const chapters = [
    ['decisions-api', t('footer.columns.docs.links.quickStart')],
    ['decisions-conversion', t('Request conversion')],
    ['decisions-providers', t('Provider')],
    ['decisions-tools', 'HookTS'],
    ['decisions-billing', t('Billing')],
    ['decisions-errors', t('Error')],
  ]
  return (
    <article
      aria-labelledby='decisions-title'
      className='flex min-w-0 flex-col gap-10 text-sm leading-relaxed max-sm:[&_pre]:wrap-anywhere max-sm:[&_pre]:whitespace-pre-wrap'
    >
      <header
        id='decisions'
        tabIndex={-1}
        className='flex scroll-mt-24 flex-col gap-3 outline-none'
      >
        <h2
          id='decisions-title'
          className='text-xl font-semibold tracking-tight'
        >
          {guideTitle(t, 'decisions')}
        </h2>
        <p>{t('apiDocs.decisions.core')}</p>
        <nav
          aria-label={guideTitle(t, 'decisions')}
          className='border-s-2 ps-4'
        >
          <ul className='flex flex-wrap gap-x-5 gap-y-2'>
            {chapters.map(([hash, label]) => (
              <li key={hash}>
                <Link to='/docs' hash={hash} className={chapterStyle}>
                  {label}
                </Link>
              </li>
            ))}
          </ul>
        </nav>
      </header>
      <HookSection
        id='decisions-api'
        title={t('footer.columns.docs.links.quickStart')}
      >
        <p>{t('apiDocs.decisions.start')}</p>
        {decisionEndpoints.map((endpoint) => (
          <DecisionExample
            key={endpoint.path}
            endpoint={endpoint}
            baseUrl={props.baseUrl}
          />
        ))}
        <Link to='/docs' hash='systemone' className={chapterStyle}>
          POST /systemone/v1/systemone
        </Link>
      </HookSection>
      <HookSection id='decisions-conversion' title={t('Request conversion')}>
        <dl className='divide-y rounded-md border px-3'>
          {[
            [
              'OpenAI Decisions',
              'input · questions[] · answers[]',
              'predicate · choice · score',
            ],
            [
              'System One',
              'state · questions{} · answers{}',
              'noul · choice · score · box',
            ],
            [
              'Gemini Decisions',
              'input · questions{} · answers{}',
              'noul · choice · score',
            ],
          ].map(([label, fields, kinds]) => (
            <div
              key={label}
              className='grid gap-2 py-3 md:grid-cols-[10rem_minmax(0,1fr)]'
            >
              <dt className='font-medium'>{label}</dt>
              <dd className='flex flex-col font-mono text-xs leading-relaxed'>
                <span>{fields}</span>
                <span>{kinds}</span>
              </dd>
            </div>
          ))}
        </dl>
        <p>{t('apiDocs.decisions.scores')}</p>
        <p>{t('apiDocs.decisions.media')}</p>
        <p>{t('apiDocs.decisions.loss')}</p>
        <ul className='flex flex-wrap gap-2 font-mono text-xs wrap-anywhere'>
          {[
            'flatten_messages',
            'stringify_structured_input',
            'stringify_descriptions',
            'allow_image_reordering',
            'omit_optional_metadata',
          ].map((policy) => (
            <li key={policy} className='bg-muted rounded px-2 py-1'>
              {policy}
            </li>
          ))}
        </ul>
      </HookSection>
      <HookSection id='decisions-providers' title={t('Provider')}>
        <ul className='flex flex-wrap gap-x-5 gap-y-2'>
          {providers.map(([label, url]) => (
            <li key={url}>
              <a
                className={chapterStyle}
                href={url}
                target='_blank'
                rel='noopener noreferrer'
              >
                {label}
              </a>
            </li>
          ))}
        </ul>
      </HookSection>
      <HookSection id='decisions-tools' title='ctx.tools.decide()'>
        <p>{t('apiDocs.decisions.tool')}</p>
        <DocsCode title='HookTS' code={decisionHook} copyLabel={t('Copy')} />
        <Link to='/docs' hash='hooks-reference' className={chapterStyle}>
          {guideTitle(t, 'hooks')}
        </Link>
      </HookSection>
      <HookSection id='decisions-billing' title={t('Billing')}>
        <p>{t('apiDocs.decisions.budget')}</p>
        <p>{t('apiDocs.decisions.retry')}</p>
      </HookSection>
      <HookSection id='decisions-errors' title={t('Error')}>
        <p>{t('apiDocs.decisions.errors')}</p>
        <dl className='grid gap-2 md:grid-cols-[10rem_minmax(0,1fr)]'>
          <dt>OpenAI Decisions</dt>
          <dd>
            <code>error.message · answers[].type = refusal</code>
          </dd>
          <dt>System One</dt>
          <dd>
            <code>detail.error_type = content_refusal</code>
          </dd>
          <dt>Gemini Decisions</dt>
          <dd>
            <code>error.code · error.status · error.message</code>
          </dd>
        </dl>
      </HookSection>
    </article>
  )
}

type DecisionExampleProps = {
  endpoint: (typeof decisionEndpoints)[number]
  baseUrl: string
}

function DecisionExample(props: DecisionExampleProps) {
  const { t } = useTranslation()
  const endpoint = `POST ${props.endpoint.path}`
  const samples = decisionExamples(props.baseUrl, props.endpoint.path)
  return (
    <section aria-label={endpoint} className='flex min-w-0 flex-col gap-2'>
      <h3 className='font-medium'>{props.endpoint.label}</h3>
      <code className='text-muted-foreground'>{endpoint}</code>
      <Tabs defaultValue='cURL' className='min-w-0'>
        <TabsList
          variant='line'
          aria-label={endpoint}
          className='max-w-full flex-wrap group-data-horizontal/tabs:h-auto'
        >
          {Object.keys(samples).map((language) => (
            <TabsTrigger key={language} value={language}>
              {language === 'response.json' ? t('Response') : language}
            </TabsTrigger>
          ))}
        </TabsList>
        {Object.entries(samples).map(([language, code]) => (
          <TabsContent key={language} value={language} className='min-w-0'>
            <DocsCode
              code={code}
              title={language}
              copyLabel={t('apiDocs.sample.copyEndpoint', {
                defaultValue: 'Copy {{language}} example for {{endpoint}}',
                language,
                endpoint,
              })}
            />
          </TabsContent>
        ))}
      </Tabs>
    </section>
  )
}
