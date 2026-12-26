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
import { useState, type ReactElement } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Spinner } from '@/components/ui/spinner'
import { handleServerError } from '@/lib/handle-server-error'
import { AuthOperationError } from '@/lib/secure-verification'
import { createServerError } from '@/lib/server-error-message'

import { wechatLoginByCode } from '../api'
import { useAuthRedirect } from '../hooks/use-auth-redirect'
import type { SystemStatus } from '../types'

type WeChatLoginDialogProps = {
  status: SystemStatus
  open: boolean
  disabled: boolean
  redirectTo?: string
  onOpenChange: (open: boolean) => void
}

export function WeChatLoginDialog(props: WeChatLoginDialogProps): ReactElement {
  const { t } = useTranslation()
  const { handleLoginResult } = useAuthRedirect()
  const [wechatCode, setWeChatCode] = useState('')
  const [isWeChatSubmitting, setIsWeChatSubmitting] = useState(false)
  const loginFailedMessage = t('Login failed')
  const status = props.status
  const wechatQrCodeUrl =
    status.wechat_qrcode ||
    status.wechat_qr_code ||
    status.wechat_qrcode_image_url ||
    status.wechat_qr_code_image_url ||
    status.wechat_account_qrcode_image_url ||
    status.WeChatAccountQRCodeImageURL ||
    status.data?.wechat_qrcode ||
    status.data?.WeChatAccountQRCodeImageURL ||
    ''

  const handleWeChatDialogChange = (open: boolean) => {
    if (isWeChatSubmitting && !open) return
    props.onOpenChange(open)
    if (!open) {
      setWeChatCode('')
    }
  }

  async function handleWeChatLogin(): Promise<void> {
    if (props.disabled || isWeChatSubmitting) return
    if (!wechatCode.trim()) {
      toast.error(t('Please enter the verification code'))
      return
    }

    setIsWeChatSubmitting(true)
    try {
      const res = await wechatLoginByCode(wechatCode)
      if (res?.success) {
        setWeChatCode('')
        props.onOpenChange(false)
        if (await handleLoginResult(res.data, props.redirectTo)) {
          toast.success(t('Signed in via WeChat'))
        }
      } else {
        handleServerError(createServerError(res, loginFailedMessage))
      }
    } catch (error: unknown) {
      handleServerError(
        new AuthOperationError(loginFailedMessage, undefined, { cause: error })
      )
    } finally {
      setIsWeChatSubmitting(false)
    }
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={handleWeChatDialogChange}
      title={t('WeChat sign in')}
      description={t(
        'Scan the QR code to follow the official account and reply with “验证码” to receive your verification code.'
      )}
      contentClassName='max-w-sm'
      headerClassName='text-left'
      contentHeight='auto'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={() => handleWeChatDialogChange(false)}
            disabled={isWeChatSubmitting}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            onClick={handleWeChatLogin}
            disabled={
              isWeChatSubmitting || !wechatCode.trim() || props.disabled
            }
            className='gap-2'
          >
            {isWeChatSubmitting ? (
              <Spinner className='h-4 w-4 animate-spin' />
            ) : null}
            {t('Confirm')}
          </Button>
        </>
      }
    >
      {wechatQrCodeUrl ? (
        <div className='flex justify-center'>
          <img
            src={wechatQrCodeUrl}
            alt={t('WeChat login QR code')}
            className='h-40 w-40 rounded-md border object-contain'
          />
        </div>
      ) : (
        <p className='text-muted-foreground text-sm'>
          {t('QR code is not configured. Please contact support.')}
        </p>
      )}
      <div className='grid gap-2'>
        <Label htmlFor='wechat-code'>{t('Verification code')}</Label>
        <Input
          id='wechat-code'
          placeholder={t('Enter the verification code')}
          value={wechatCode}
          onChange={(event) => setWeChatCode(event.target.value)}
          autoComplete='one-time-code'
        />
      </div>
    </Dialog>
  )
}
