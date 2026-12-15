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
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { useMediaQuery } from '@/hooks'

import type { ApiEndpointDoc } from '../constants'
import {
  endpointAuthLabel,
  endpointRequestShapeLabel,
  endpointStreamDescription,
  endpointStreamLabel,
} from '../lib/copy'

/** Below this width five columns no longer fit side by side. */
const STACKED_MATRIX_QUERY = '(max-width: 767px)'

type EndpointRow = ApiEndpointDoc & {
  /** Path with the chosen model filled in and the reported path preferred. */
  path: string
  description: string
}

type EndpointTableProps = {
  rows: EndpointRow[]
  labelledBy: string
}

/**
 * One protocol's endpoint matrix: method and path, purpose, streaming support,
 * authentication difference and request shape.
 *
 * The browser's own find reaches a table, so the matrix stays a table for as
 * long as its five columns fit. Under 768px the same endpoints render as one
 * card each, where every field keeps its own label instead of being squeezed
 * into a narrower column, and a long path scrolls inside its own cell.
 */
export function EndpointTable(props: EndpointTableProps) {
  const stacked = useMediaQuery(STACKED_MATRIX_QUERY)

  if (stacked) {
    return (
      <StackedEndpointList rows={props.rows} labelledBy={props.labelledBy} />
    )
  }
  return <EndpointMatrixTable rows={props.rows} labelledBy={props.labelledBy} />
}

function EndpointPath(props: { row: EndpointRow }) {
  return (
    <div className='flex min-w-0 items-start gap-2'>
      <Badge
        variant={props.row.method === 'GET' ? 'secondary' : 'outline'}
        className='mt-0.5'
      >
        {props.row.method}
      </Badge>
      <div className='min-w-0 flex-1 overflow-x-auto'>
        <code className='font-mono text-[13px] whitespace-nowrap'>
          {props.row.path}
        </code>
      </div>
    </div>
  )
}

function StreamCell(props: { row: EndpointRow }) {
  const { t } = useTranslation()
  const streams = props.row.stream === 'sse'
  const description = endpointStreamDescription(t, props.row.stream)

  return (
    <div className='flex flex-wrap items-center gap-1.5'>
      <Badge
        variant={streams ? 'secondary' : 'outline'}
        aria-label={description}
      >
        {endpointStreamLabel(t, props.row.stream)}
      </Badge>
      <span className='text-muted-foreground min-w-0 text-xs'>
        {description}
      </span>
    </div>
  )
}

function EndpointMatrixTable(props: {
  rows: EndpointRow[]
  labelledBy: string
}) {
  const { t } = useTranslation()

  return (
    <Table
      aria-labelledby={props.labelledBy}
      withContainer={false}
      className='table-fixed border-y'
    >
      <TableHeader>
        <TableRow className='transition-none'>
          <TableHead
            scope='col'
            className='w-[26%] wrap-anywhere whitespace-normal'
          >
            {t('apiDocs.table.endpoint', {
              defaultValue: 'Method and path',
            })}
          </TableHead>
          <TableHead scope='col' className='wrap-anywhere whitespace-normal'>
            {t('apiDocs.table.description', { defaultValue: 'Description' })}
          </TableHead>
          <TableHead
            scope='col'
            className='w-40 wrap-anywhere whitespace-normal'
          >
            {t('apiDocs.table.streaming', { defaultValue: 'Streaming' })}
          </TableHead>
          <TableHead
            scope='col'
            className='w-[18%] wrap-anywhere whitespace-normal'
          >
            {t('apiDocs.table.auth', { defaultValue: 'Authentication' })}
          </TableHead>
          <TableHead
            scope='col'
            className='w-[20%] wrap-anywhere whitespace-normal'
          >
            {t('apiDocs.table.requestShape', {
              defaultValue: 'Request shape',
            })}
          </TableHead>
        </TableRow>
      </TableHeader>
      <TableBody className='[&>tr]:h-auto'>
        {props.rows.map((row) => (
          <TableRow key={row.id} className='transition-none'>
            <TableHead
              scope='row'
              className='h-auto py-2 align-top text-sm font-medium wrap-anywhere whitespace-normal'
            >
              <EndpointPath row={row} />
            </TableHead>
            <TableCell className='text-muted-foreground py-2 align-top wrap-anywhere whitespace-normal'>
              {row.description}
            </TableCell>
            <TableCell className='py-2 align-top wrap-anywhere whitespace-normal'>
              <StreamCell row={row} />
            </TableCell>
            <TableCell className='text-muted-foreground py-2 align-top wrap-anywhere whitespace-normal'>
              {endpointAuthLabel(t, row.authOverride)}
            </TableCell>
            <TableCell className='py-2 align-top wrap-anywhere whitespace-normal'>
              <code className='font-mono text-xs'>
                {endpointRequestShapeLabel(t, row.requestShape)}
              </code>
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  )
}

function StackedEndpointList(props: {
  rows: EndpointRow[]
  labelledBy: string
}) {
  const { t } = useTranslation()

  return (
    <ul
      aria-labelledby={props.labelledBy}
      className='divide-border flex flex-col divide-y border-y'
    >
      {props.rows.map((row) => (
        <li
          key={row.id}
          className='flex min-w-0 flex-col gap-2 py-3 first:pt-2'
        >
          <EndpointPath row={row} />
          <p className='text-muted-foreground text-sm leading-relaxed'>
            {row.description}
          </p>
          <dl className='grid grid-cols-[max-content_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-sm'>
            <dt className='text-muted-foreground'>
              {t('apiDocs.table.streaming', { defaultValue: 'Streaming' })}
            </dt>
            <dd className='min-w-0'>
              <StreamCell row={row} />
            </dd>
            <dt className='text-muted-foreground'>
              {t('apiDocs.table.auth', { defaultValue: 'Authentication' })}
            </dt>
            <dd className='min-w-0 wrap-anywhere'>
              {endpointAuthLabel(t, row.authOverride)}
            </dd>
            <dt className='text-muted-foreground'>
              {t('apiDocs.table.requestShape', {
                defaultValue: 'Request shape',
              })}
            </dt>
            <dd className='min-w-0 wrap-anywhere'>
              <code className='font-mono text-xs'>
                {endpointRequestShapeLabel(t, row.requestShape)}
              </code>
            </dd>
          </dl>
        </li>
      ))}
    </ul>
  )
}
