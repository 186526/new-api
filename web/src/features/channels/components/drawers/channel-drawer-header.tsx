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
import { ArrowLeft, ChevronDown, ClipboardPaste, Server } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { sideDrawerHeaderClassName } from '@/components/drawer-layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import {
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { cn } from '@/lib/utils'

import { CHANNEL_STATUS_LABELS } from '../../constants'
import { ChannelQuickOptions } from '../channel-quick-options'
import { ChannelTypeLogo } from '../channel-type-badge'
import type { ChannelEditor } from './use-channel-editor'

export function ChannelDrawerHeader({ editor }: { editor: ChannelEditor }) {
  const { t } = useTranslation()

  const {
    canEditSensitive,
    isEditing,
    sensitiveLocked,
    providerTarget,
    setChoosingProvider,
    viewportWide,
    showProviderPicker,
    providerControlRef,
    form,
    currentType,
    currentStatus,
    channelData,
    channelError,
  } = editor.draft
  const {
    pasteConnectionInfoFromClipboard,
    isChannelDetailLoading,
    boundTaskPlugin,
    providerLabel,
  } = editor.provider
  const { confirmEnablePassthrough, isSubmitting } = editor.submission

  let description = t(
    'Configure the connection and models, then create the channel.'
  )
  if (showProviderPicker && providerTarget) {
    description = `${t('Current:')} ${providerLabel}`
  } else if (isEditing) {
    description = t(
      "Update channel configuration and click save when you're done."
    )
  } else if (showProviderPicker) {
    description = t('Choose a provider or plugin to configure your channel.')
  }

  return (
    <SheetHeader className={sideDrawerHeaderClassName('pr-12 sm:pr-14')}>
      <div className='flex flex-col gap-2'>
        <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
          <div className='flex min-w-0 items-center gap-2 sm:gap-3'>
            <SheetTitle className='flex shrink-0 items-center gap-2 sm:gap-3'>
              <IconBadge tone='info' size='title'>
                <Server className='size-5' />
              </IconBadge>
              <span>{isEditing ? t('Edit Channel') : t('Create Channel')}</span>
            </SheetTitle>
            {(!showProviderPicker || providerTarget) && (
              <Button
                ref={providerControlRef}
                type='button'
                variant='outline'
                aria-label={
                  showProviderPicker
                    ? t('Back to configuration')
                    : t('Change provider')
                }
                aria-description={providerLabel}
                title={providerLabel}
                className='min-w-0 shrink gap-2 sm:max-w-md'
                disabled={
                  isSubmitting ||
                  (!showProviderPicker &&
                    (!canEditSensitive || (isEditing && !channelData?.data)))
                }
                onClick={() => setChoosingProvider(!showProviderPicker)}
              >
                {showProviderPicker ? (
                  <>
                    <ArrowLeft className='size-4' aria-hidden='true' />
                    <span className='shrink-0 sm:hidden'>{t('Back')}</span>
                    <span className='hidden shrink-0 sm:inline'>
                      {t('Back to configuration')}
                    </span>
                  </>
                ) : (
                  <ChannelTypeLogo
                    type={currentType}
                    plugin={boundTaskPlugin}
                    size={18}
                  />
                )}
                <span className='min-w-0 truncate'>{providerLabel}</span>
                {!showProviderPicker && (
                  <>
                    <span className='hidden shrink-0 sm:inline'>
                      {t('Change provider')}
                    </span>
                    <ChevronDown className='size-4' aria-hidden='true' />
                  </>
                )}
              </Button>
            )}
          </div>
          {!isEditing && !showProviderPicker && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='shrink-0'
              onClick={pasteConnectionInfoFromClipboard}
            >
              <ClipboardPaste className='size-4' />
              <span>{t('Paste Connection Info')}</span>
            </Button>
          )}
        </div>
        <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
          <div className='flex min-w-0 flex-wrap items-center gap-2 sm:flex-1'>
            {isEditing && channelData?.data && (
              <Badge variant='secondary' className='shrink-0'>
                {t(
                  CHANNEL_STATUS_LABELS[
                    currentStatus as keyof typeof CHANNEL_STATUS_LABELS
                  ] || 'Unknown'
                )}
              </Badge>
            )}
            <SheetDescription
              className={cn(showProviderPicker && providerTarget && 'truncate')}
              title={
                showProviderPicker && providerTarget ? description : undefined
              }
            >
              {description}
            </SheetDescription>
          </div>
          {viewportWide &&
            !showProviderPicker &&
            !channelError &&
            !isChannelDetailLoading && (
              <ChannelQuickOptions
                form={form}
                layout='inline'
                channelType={currentType}
                sensitiveLocked={sensitiveLocked}
                disabled={isSubmitting}
                className='sm:justify-end'
                confirmEnablePassthrough={confirmEnablePassthrough}
              />
            )}
        </div>
      </div>
    </SheetHeader>
  )
}
