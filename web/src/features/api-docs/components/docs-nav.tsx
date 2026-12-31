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
import { SearchIcon } from 'lucide-react'
import { type ComponentProps, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Kbd } from '@/components/ui/kbd'
import { cn } from '@/lib/utils'

import type { ApiProtocolGroup, ApiProtocolId } from '../constants'
import type { OpenGuide, SupportedEndpointMap } from '../lib/command-index'
import { groupTitle, guideTitle, protocolTitle } from '../lib/copy'
import { DocsCommandPalette } from './docs-command-palette'

const ProtocolLink = createLink(function ProtocolAnchor(
  props: ComponentProps<'a'>
) {
  return (
    <a
      {...props}
      aria-current={props['aria-current'] === 'page' ? 'location' : undefined}
    />
  )
})

const GUIDE_LINK_CLASS =
  'text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-ring block rounded-md px-2 py-1.5 focus-visible:outline-2 focus-visible:-outline-offset-2'

type DocsNavProps = {
  /** Groups to render; the page passes the ones the active filter shows. */
  groups: ApiProtocolGroup[]
  /**
   * Opens one protocol section from the search panel. The page supplies it
   * because the page owns the protocol filter a hidden section has to clear.
   */
  onOpenSection: (anchor: ApiProtocolId) => void
  /** Opens one guide section below the protocols. */
  onOpenGuide?: OpenGuide
  /** The protocol filter hides the guides, as it hides protocol sections. */
  hideGuides?: boolean
  supportedEndpoint?: SupportedEndpointMap
}

export function DocsNav(props: DocsNavProps) {
  const { t } = useTranslation()
  const [paletteOpen, setPaletteOpen] = useState(false)

  return (
    <nav
      aria-label={t('apiDocs.nav.label', {
        defaultValue: 'Protocol navigation',
      })}
      className='min-w-0 self-start border-b pb-5 text-sm lg:sticky lg:top-20 lg:max-h-[calc(100dvh-6rem)] lg:overflow-y-auto lg:border-e lg:border-b-0 lg:pe-4 lg:pb-0'
    >
      <div className='flex min-w-0 flex-col gap-4'>
        <div className='flex min-w-0 flex-wrap items-center gap-2 lg:flex-col lg:items-stretch'>
          <Button
            type='button'
            variant='outline'
            onClick={() => setPaletteOpen(true)}
            className='text-muted-foreground hover:text-foreground w-full min-w-0 shrink justify-start gap-2 font-normal'
          >
            <SearchIcon aria-hidden='true' />
            <span className='min-w-0 flex-1 truncate text-start'>
              {t('apiDocs.palette.trigger', {
                defaultValue: 'Search the docs',
              })}
            </span>
            <Kbd aria-hidden='true'>⌘K</Kbd>
          </Button>
        </div>

        {props.groups.map((group) => (
          <div key={group.id}>
            <p className='text-muted-foreground mb-2 px-2 text-xs font-medium tracking-wide uppercase'>
              {groupTitle(t, group.id)}
            </p>
            <ul className='flex flex-wrap gap-1 lg:flex-col'>
              {group.protocols.map((protocol) => (
                <li key={protocol.id}>
                  <ProtocolLink
                    to='/docs'
                    hash={protocol.id}
                    activeOptions={{
                      exact: true,
                      includeHash: true,
                      includeSearch: false,
                    }}
                    role='link'
                    onClick={(event) => {
                      if (
                        event.defaultPrevented ||
                        event.metaKey ||
                        event.ctrlKey ||
                        event.altKey ||
                        event.shiftKey
                      ) {
                        return
                      }
                      document
                        .querySelector<HTMLElement>(`#${protocol.id}`)
                        ?.focus({ preventScroll: true })
                    }}
                    className='text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-ring aria-[current=location]:bg-muted aria-[current=location]:text-foreground block rounded-md px-2 py-1.5 focus-visible:outline-2 focus-visible:-outline-offset-2 aria-[current=location]:font-semibold'
                  >
                    {protocolTitle(t, protocol.id)}
                  </ProtocolLink>
                </li>
              ))}
            </ul>
          </div>
        ))}

        {!props.hideGuides && (
          <div className='border-t pt-3'>
            <p className='text-muted-foreground mb-2 px-2 text-xs font-medium tracking-wide uppercase'>
              {t('apiDocs.nav.gateway', { defaultValue: 'Gateway' })}
            </p>
            <ul className='flex flex-wrap gap-1 lg:flex-col'>
              <li>
                <button
                  type='button'
                  className={cn(GUIDE_LINK_CLASS, 'w-full text-start')}
                  onClick={() => props.onOpenGuide?.('replay')}
                >
                  {t('apiDocs.nav.replay', {
                    defaultValue: 'Replay guide',
                  })}
                </button>
              </li>
              <li>
                <button
                  type='button'
                  className={cn(GUIDE_LINK_CLASS, 'w-full text-start')}
                  onClick={() => props.onOpenGuide?.('hooks')}
                >
                  {t('apiDocs.nav.hooks', {
                    defaultValue: 'Hook script guide',
                  })}
                </button>
              </li>
              <li>
                <Button
                  type='button'
                  variant='ghost'
                  className={cn(
                    GUIDE_LINK_CLASS,
                    'h-auto w-full text-start font-normal'
                  )}
                  onClick={() => props.onOpenGuide?.('decisions')}
                >
                  {guideTitle(t, 'decisions')}
                </Button>
              </li>
            </ul>
          </div>
        )}
      </div>

      <DocsCommandPalette
        open={paletteOpen}
        onOpenChange={setPaletteOpen}
        onOpenSection={props.onOpenSection}
        onOpenGuide={props.onOpenGuide}
        supportedEndpoint={props.supportedEndpoint}
      />
    </nav>
  )
}
