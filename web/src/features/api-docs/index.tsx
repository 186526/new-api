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
import { Link, useLocation, useNavigate } from '@tanstack/react-router'
import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { PublicLayout } from '@/components/layout'
import { Footer } from '@/components/layout/components/footer'
import { usePricingData } from '@/features/pricing/hooks'
import { useMediaQuery } from '@/hooks/use-media-query'
import { useStatus } from '@/hooks/use-status'
import { useAuthStore } from '@/stores/auth-store'

import { ClientRoutingMatrix } from './components/client-routing-matrix'
import { DecisionsGuide } from './components/decisions-guide'
import { DocsNav } from './components/docs-nav'
import { HooksGuide } from './components/hooks-guide'
import { KimiCodeConfig } from './components/kimi-code-config'
import { McpTools } from './components/mcp-tools'
import { ProtocolFilterBar } from './components/protocol-filter-bar'
import { ProtocolSection } from './components/protocol-section'
import { QuickStart } from './components/quick-start'
import { ReplayGuide } from './components/replay-guide'
import { SystemOneBodyExample } from './components/systemone-body-example'
import {
  ALPHA_SEARCH_ENDPOINT_TYPE,
  API_GUIDE_ANCHORS,
  API_PROTOCOLS,
  groupsForFilter,
  isGuideAnchor,
  isProtocolVisible,
  protocolIdFromHash,
  type ApiGuideAnchor,
  type ApiProtocolFilter,
  type ApiProtocolId,
} from './constants'
import type { OpenGuide, SupportedEndpointMap } from './lib/command-index'
import { groupSummary, groupTitle, guideTitle } from './lib/copy'
import { pickModelsByProtocol, resolveBaseUrl } from './lib/models'

type DocsAnchor = ApiProtocolId | ApiGuideAnchor

export function ApiDocs(props: { initialGroup?: string } = {}) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const { auth } = useAuthStore()
  const hash = useLocation({ select: (location) => location.hash })
  const navigate = useNavigate()
  const hashAnchor = hash.replace(/^#/, '')
  const match = /^(hooks|decisions)-[\w-]+$/.exec(hashAnchor)
  const chapter = match?.[0]
  const guide = match?.[1] ?? hashAnchor
  const anchoredProtocol: DocsAnchor | null = isGuideAnchor(guide)
    ? guide
    : protocolIdFromHash(hash)
  const [filter, setFilter] = useState<ApiProtocolFilter>('all')
  const [pendingAnchor, setPendingAnchor] = useState<DocsAnchor | null>(null)
  const [seenAnchor, setSeenAnchor] = useState<string | null>(null)
  const guidesHidden = filter === 'model'
  const reducedMotion = useMediaQuery('(prefers-reduced-motion: reduce)')

  // A hash names one protocol. Reset the filter only when that protocol is
  // hidden by it: a reader who filtered to model protocols and then clicked a
  // model protocol wants to keep the filter, while one who arrives at #mcp
  // from outside must not land on a section the filter removed.
  if (hashAnchor !== seenAnchor) {
    setSeenAnchor(hashAnchor)
    if (anchoredProtocol && isGuideAnchor(anchoredProtocol)) {
      if (guidesHidden) setFilter('all')
      setPendingAnchor(anchoredProtocol)
    } else if (anchoredProtocol) {
      if (!isProtocolVisible(filter, anchoredProtocol)) setFilter('all')
      setPendingAnchor(anchoredProtocol)
    }
  }

  useEffect(() => {
    if (!pendingAnchor) return
    if (
      pendingAnchor &&
      !isGuideAnchor(pendingAnchor) &&
      !isProtocolVisible(filter, pendingAnchor)
    ) {
      return
    }
    const section =
      pendingAnchor === guide && chapter
        ? document.querySelector(`#${chapter}`)
        : null
    const target = section ?? document.querySelector(`#${pendingAnchor}`)
    if (target instanceof HTMLDetailsElement) target.open = true
    target?.scrollIntoView({
      behavior: reducedMotion ? 'auto' : 'smooth',
      block: 'start',
    })
    setPendingAnchor(null)
  }, [pendingAnchor, filter, reducedMotion, chapter, guide])

  /**
   * Opens one protocol from the search panel. A hidden protocol has no section
   * to scroll to, and the address may already name it, in which case no hash
   * change reaches the block above: clearing the filter and queueing the anchor
   * here is what mounts the section before the scroll effect runs.
   */
  const openSection = useCallback(
    (anchor: ApiProtocolId) => {
      if (protocolIdFromHash(hash) !== anchor) {
        void navigate({ to: '/docs', hash: anchor })
      }
      if (!isProtocolVisible(filter, anchor)) setFilter('all')
      setPendingAnchor(anchor)
    },
    [filter, hash, navigate]
  )

  const openGuide = useCallback<OpenGuide>(
    (anchor, example) => {
      const target = anchor === 'hooks' && example ? `hooks-${example}` : anchor
      if (filter === 'model') setFilter('all')
      if (hashAnchor !== target) {
        void navigate({ to: '/docs', hash: target })
        return
      }
      setPendingAnchor(anchor)
    },
    [filter, hashAnchor, navigate]
  )

  const groups = useMemo(() => groupsForFilter(filter), [filter])
  // The page is public, and `/api/pricing` needs a session: asking for it while
  // signed out answers 401 and the shared interceptor sends the visitor to
  // /sign-in. Signed-in visitors get real model names; everyone else sees the
  // documented fallback names from `API_PROTOCOLS`.
  const { models, endpointMap } = usePricingData(Boolean(auth.user))

  const baseUrl = useMemo(() => resolveBaseUrl(status), [status])
  const modelsByProtocol = useMemo(
    () => pickModelsByProtocol(API_PROTOCOLS, models),
    [models]
  )

  const alphaSearchModel = models?.find((model) =>
    model.supported_endpoint_types?.includes(ALPHA_SEARCH_ENDPOINT_TYPE)
  )?.model_name

  return (
    <PublicLayout showMainContainer={false}>
      <main className='mx-auto w-full max-w-6xl px-4 pt-24 pb-16 sm:px-6 lg:px-8'>
        <header className='flex flex-col gap-8 border-b pb-8'>
          <div>
            <h1 className='text-3xl leading-tight font-semibold tracking-tight sm:text-4xl'>
              {t('apiDocs.title', { defaultValue: 'API Reference' })}
            </h1>
            <p className='text-muted-foreground mt-3 max-w-md text-sm leading-relaxed'>
              {t('apiDocs.subtitle', {
                defaultValue:
                  'One gateway, several wire protocols. Every example calls this site with your API key.',
              })}
            </p>
          </div>
          <nav
            className='flex flex-wrap gap-2'
            aria-label={t('apiDocs.title', { defaultValue: 'API Reference' })}
          >
            {[
              ['quick-start', t('footer.columns.docs.links.quickStart')],
              ['clients', t('Client setup')],
              ['model-group-heading', t('apiDocs.palette.protocols')],
              ['tools-group-heading', t('apiDocs.gatewayTools')],
              ['mcp', t('apiDocs.filter.service')],
              ...API_GUIDE_ANCHORS.map((guide) => [
                guide,
                guideTitle(t, guide),
              ]),
            ].map(([id, label]) => (
              <Link
                key={id}
                to='/docs'
                hash={id}
                onClick={() => setFilter('all')}
                className='hover:bg-muted focus-visible:ring-ring rounded-md border px-3 py-2 text-sm font-medium focus-visible:ring-2'
              >
                {label}
              </Link>
            ))}
          </nav>
          <div className='scroll-mt-24' id='quick-start'>
            <QuickStart baseUrl={baseUrl} modelsByProtocol={modelsByProtocol} />
          </div>
        </header>

        <div className='scroll-mt-24 pt-8' id='clients'>
          <ClientRoutingMatrix />
        </div>

        <div className='grid grid-cols-1 gap-8 pt-8 lg:grid-cols-[13rem_minmax(0,1fr)] lg:gap-10'>
          <DocsNav
            groups={groups}
            hideGuides={guidesHidden}
            onOpenGuide={openGuide}
            onOpenSection={openSection}
            supportedEndpoint={endpointMap as SupportedEndpointMap}
          />

          <div className='flex min-w-0 flex-col gap-10'>
            <ProtocolFilterBar value={filter} onChange={setFilter} />

            {groups.map((group, index) => (
              <section
                key={group.id}
                aria-labelledby={`${group.id}-group-heading`}
                className={
                  index === 0
                    ? 'flex flex-col gap-8'
                    : 'flex flex-col gap-8 border-t pt-12'
                }
              >
                <header>
                  <h2
                    id={`${group.id}-group-heading`}
                    className='scroll-mt-24 text-xl font-semibold tracking-tight'
                  >
                    {groupTitle(t, group.id)}
                  </h2>
                  <p className='text-muted-foreground mt-2 max-w-3xl text-sm leading-relaxed'>
                    {groupSummary(t, group.id)}
                  </p>
                </header>

                <div className='flex min-w-0 flex-col gap-12'>
                  {group.protocols.map((protocol) => (
                    <ProtocolSection
                      key={protocol.id}
                      baseUrl={baseUrl}
                      model={
                        protocol.id === 'mcp'
                          ? ''
                          : (modelsByProtocol[protocol.id] ??
                            protocol.fallbackModel)
                      }
                      protocol={protocol}
                      alphaSearchModel={alphaSearchModel}
                      supportedEndpoint={
                        endpointMap as Record<string, { path?: string }>
                      }
                    >
                      {protocol.id === 'mcp' && <McpTools />}
                      {protocol.id === 'systemone' && <SystemOneBodyExample />}
                      {protocol.id === 'moonshot-service' && (
                        <KimiCodeConfig
                          baseUrl={baseUrl}
                          initialGroup={props.initialGroup}
                        />
                      )}
                    </ProtocolSection>
                  ))}
                </div>
              </section>
            ))}

            {!guidesHidden && (
              <section
                aria-label={t('apiDocs.nav.gateway', {
                  defaultValue: 'Gateway',
                })}
                className='border-t pt-12'
              >
                <div className='flex flex-col gap-12'>
                  <ReplayGuide />
                  <HooksGuide />
                  <DecisionsGuide baseUrl={baseUrl} />
                </div>
              </section>
            )}
          </div>
        </div>
      </main>
      <Footer />
    </PublicLayout>
  )
}
