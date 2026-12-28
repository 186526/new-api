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
import { FileCode2, KeyRound, RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Main } from '@/components/layout'
import {
  CardStaggerContainer,
  CardStaggerItem,
} from '@/components/page-transition'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import { IconBadge } from '@/components/ui/icon-badge'
import { Skeleton } from '@/components/ui/skeleton'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getUserHookGuardrails } from '../api'
import { UserHooksCard } from './user-hooks-card'

function LoadingCard() {
  return <Skeleton className='h-96 w-full rounded-xl' />
}

function ErrorCard(props: { onRetry: () => void }) {
  const { t } = useTranslation()
  return (
    <Card data-card-hover='false'>
      <CardContent>
        <Empty>
          <EmptyHeader>
            <EmptyMedia variant='icon'>
              <FileCode2 />
            </EmptyMedia>
            <EmptyTitle>{t('hooks.user.availability')}</EmptyTitle>
            <EmptyDescription>
              {t('hooks.user.availabilityHelp')}
            </EmptyDescription>
            <p className='text-muted-foreground text-xs'>
              {t('Console → Admin → Gateway Hook → User Hook')}
            </p>
          </EmptyHeader>
          <EmptyContent>
            <Button variant='outline' onClick={props.onRetry}>
              <RefreshCw data-icon='inline-start' />
              {t('Retry')}
            </Button>
          </EmptyContent>
        </Empty>
      </CardContent>
    </Card>
  )
}

function UserHooksUnavailable() {
  const { t } = useTranslation()
  return (
    <Card data-card-hover='false'>
      <CardContent>
        <Empty>
          <EmptyHeader>
            <EmptyMedia variant='icon'>
              <FileCode2 />
            </EmptyMedia>
            <EmptyTitle>{t('hooks.user.availability')}</EmptyTitle>
            <EmptyDescription>
              {t('hooks.user.availabilityHelp')}
            </EmptyDescription>
            <p className='text-muted-foreground text-xs'>
              {t('Console → Admin → Gateway Hook → User Hook')}
            </p>
          </EmptyHeader>
        </Empty>
      </CardContent>
    </Card>
  )
}

export function UserHooksPage() {
  const { t } = useTranslation()
  const guardrailsQuery = useQuery({
    queryKey: ['user-hook-guardrails'],
    queryFn: async () => requireServerSuccess(await getUserHookGuardrails()),
  })
  const guardrails = guardrailsQuery.data?.data
  const hooksAvailable = guardrails?.available === true
  function renderContent() {
    if (guardrailsQuery.isPending) return <LoadingCard />
    if (guardrailsQuery.isError) {
      return (
        <ErrorCard
          onRetry={() => {
            void guardrailsQuery.refetch()
          }}
        />
      )
    }
    if (guardrails?.available) {
      return <UserHooksCard guardrails={guardrails} />
    }
    return <UserHooksUnavailable />
  }
  return (
    <Main>
      <div className='min-h-0 flex-1 overflow-auto px-3 py-3 sm:px-4 sm:py-6'>
        <CardStaggerContainer className='mx-auto flex w-full max-w-7xl flex-col gap-4 sm:gap-6'>
          <CardStaggerItem>
            <header className='flex flex-wrap items-start justify-between gap-4 border-b pb-5'>
              <div className='flex min-w-0 items-start gap-3'>
                <IconBadge tone='primary' size='title'>
                  <FileCode2 />
                </IconBadge>
                <div className='flex min-w-0 flex-col gap-1'>
                  <h1 className='text-xl font-semibold tracking-tight'>
                    {t('console.userHookTitle')}
                  </h1>
                  <p className='text-muted-foreground max-w-2xl text-sm leading-relaxed'>
                    {t('console.userHookDescription')}
                  </p>
                  {hooksAvailable && (
                    <p className='text-muted-foreground max-w-2xl text-sm leading-relaxed'>
                      {t(
                        'After you create a script, bind it to an API key before it takes effect.'
                      )}
                    </p>
                  )}
                </div>
              </div>
              <Button
                variant='outline'
                size='sm'
                onClick={() => {
                  window.location.assign('/keys')
                }}
              >
                <KeyRound data-icon='inline-start' />
                {t('Go to API Keys')}
              </Button>
            </header>
          </CardStaggerItem>
          <CardStaggerItem>{renderContent()}</CardStaggerItem>
        </CardStaggerContainer>
      </div>
    </Main>
  )
}
