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
import type { ComponentProps } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { useMediaQuery } from '@/hooks/use-media-query'

import { CLIENT_ROUTES, clientRouteAnchor } from '../constants'
import {
  clientRouteApproachLabel,
  clientRouteLabel,
  protocolTitle,
} from '../lib/copy'

const RouteLink = createLink(function RouteAnchor(props: ComponentProps<'a'>) {
  return <a {...props} />
})

/**
 * One row per client a reader arrives with: the protocols its traffic lands on,
 * how to connect, and the header that carries the key. The client name links to
 * that protocol's section and scrolls to it, so the matrix opens the page
 * instead of repeating it.
 */
export function ClientRoutingMatrix() {
  const { t } = useTranslation()
  const reducedMotion = useMediaQuery('(prefers-reduced-motion: reduce)')

  return (
    <section
      aria-labelledby='client-routing-heading'
      className='flex min-w-0 flex-col gap-3'
    >
      <header>
        <h2
          id='client-routing-heading'
          className='text-lg font-semibold tracking-tight'
        >
          {t('apiDocs.routing.title', {
            defaultValue: 'Point your client here',
          })}
        </h2>
        <p className='text-muted-foreground mt-2 max-w-3xl text-sm leading-relaxed'>
          {t('apiDocs.routing.body', {
            defaultValue:
              'Find the client you already run, then open its protocol for the full contract.',
          })}
        </p>
      </header>

      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>
              {t('apiDocs.routing.column.client', { defaultValue: 'Client' })}
            </TableHead>
            <TableHead>
              {t('apiDocs.routing.column.protocol', {
                defaultValue: 'Protocol',
              })}
            </TableHead>
            <TableHead>
              {t('apiDocs.routing.column.approach', {
                defaultValue: 'How to connect',
              })}
            </TableHead>
            <TableHead>
              {t('apiDocs.routing.column.auth', {
                defaultValue: 'Key header',
              })}
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {CLIENT_ROUTES.map((route) => {
            const anchor = clientRouteAnchor(route)
            return (
              <TableRow key={route.id}>
                <TableCell className='whitespace-normal!'>
                  <RouteLink
                    to='/docs'
                    hash={anchor}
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
                      // A click that leaves the hash unchanged triggers no
                      // route change, so scroll here for every click. The page
                      // focuses the section when the hash does change.
                      document
                        .querySelector<HTMLElement>(`#${anchor}`)
                        ?.scrollIntoView({
                          behavior: reducedMotion ? 'auto' : 'smooth',
                          block: 'start',
                        })
                    }}
                    className='focus-visible:outline-ring rounded underline-offset-4 hover:underline focus-visible:outline-2 focus-visible:-outline-offset-2'
                  >
                    {clientRouteLabel(t, route.id)}
                  </RouteLink>
                </TableCell>
                <TableCell className='whitespace-normal!'>
                  <span className='font-mono! text-xs!'>
                    {route.protocols
                      .map((protocolId) => protocolTitle(t, protocolId))
                      .join(' · ')}
                  </span>
                </TableCell>
                <TableCell className='whitespace-normal!'>
                  {clientRouteApproachLabel(t, route.approach)}
                </TableCell>
                <TableCell className='whitespace-normal!'>
                  <code className='font-mono! text-xs!'>
                    {route.authHeader}
                  </code>
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </section>
  )
}
