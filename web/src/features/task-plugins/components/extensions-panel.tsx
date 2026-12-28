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
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'

import {
  getExtensionCatalog,
  type PluginBinding,
  type PluginRelease,
} from '../api'
import { ExtensionDialog } from './extension-dialog'

type EditorTarget = { release: PluginRelease; binding?: PluginBinding }

export default function ExtensionsPanel() {
  const { t } = useTranslation()
  const [target, setTarget] = useState<EditorTarget | null>(null)
  const catalog = useQuery({
    queryKey: ['plugin-extensions'],
    queryFn: ({ signal }) => getExtensionCatalog(signal),
  })
  if (catalog.isPending) return <LoadingState />
  if (catalog.isError) {
    return <ErrorState onRetry={() => void catalog.refetch()} />
  }
  const { releases, bindings, revision } = catalog.data
  return (
    <div className='h-full space-y-3 overflow-y-auto text-sm'>
      <div className='flex items-center justify-between gap-3'>
        <span className='text-muted-foreground break-all'>
          {t('Plugin revision')} · {revision || '—'}
        </span>
        <Button
          size='sm'
          variant='outline'
          disabled={catalog.isFetching}
          onClick={() => void catalog.refetch()}
        >
          {t('Refresh')}
        </Button>
      </div>
      {catalog.data.nodes?.map((node) => {
        const known = !!node.revision && !!revision
        const same = node.revision === revision
        let status = t('Unknown')
        if (known) status = same ? t('In sync') : t('Version mismatch')
        return (
          <div
            key={node.node_name}
            className='flex flex-wrap items-center gap-2'
          >
            <Badge variant={known && !same ? 'destructive' : 'secondary'}>
              {status}
            </Badge>
            <span className='break-all'>{node.node_name}</span>
            <code className='text-muted-foreground text-xs break-all'>
              {node.revision || '—'}
            </code>
          </div>
        )
      })}
      {!releases?.length && <EmptyState title={t('No plugins available')} />}
      {releases?.map((release) => (
        <section key={release.id} className='space-y-3 rounded-xl border p-3'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <div className='min-w-0'>
              <h3 className='font-medium break-all'>
                {release.key} · {release.kind} · v{release.version}
              </h3>
              <code className='text-muted-foreground text-xs break-all'>
                SHA256 {release.sha256}
              </code>
            </div>
            <Button
              size='sm'
              variant='outline'
              onClick={() => setTarget({ release })}
            >
              {t('Add instance')}
            </Button>
          </div>
          {bindings
            ?.filter((binding) => binding.release_id === release.id)
            .map((binding) => (
              <div
                className='flex flex-wrap items-center gap-2 border-t pt-2'
                key={binding.id}
              >
                <div className='min-w-0 flex-1 break-all'>
                  {binding.name}
                  <div className='text-muted-foreground text-xs'>
                    {t('Channel ID')} {binding.channel_id || '—'} · {t('Model')}{' '}
                    {binding.model || '—'}
                  </div>
                </div>
                <Badge variant={binding.enabled ? 'default' : 'secondary'}>
                  {binding.enabled ? t('Enabled') : t('Disabled')}
                </Badge>
                <Button
                  variant='outline'
                  size='sm'
                  onClick={() => setTarget({ release, binding })}
                >
                  {t('Edit')}
                </Button>
              </div>
            ))}
        </section>
      ))}
      {target && (
        <ExtensionDialog
          {...target}
          versions={releases.filter(
            (release) =>
              release.kind === target.release.kind &&
              release.key === target.release.key
          )}
          onClose={() => setTarget(null)}
        />
      )}
    </div>
  )
}
