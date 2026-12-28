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
import { useMutation } from '@tanstack/react-query'
import { useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { LoadingState } from '@/components/loading-state'
import { PasswordInput } from '@/components/password-input'
import { Turnstile } from '@/components/turnstile'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { AuthLayout } from '@/features/auth/auth-layout'
import { LegalConsent } from '@/features/auth/components/legal-consent'
import { useTurnstile } from '@/features/auth/hooks/use-turnstile'
import { useStatus } from '@/hooks/use-status'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  inviteRequest,
  needsProof,
  type Resolution,
  type Status,
} from './public-api'

type Stage =
  | { kind: 'loading' }
  | { kind: 'proof'; invite: Resolution }
  | { kind: 'account'; ticket: string; approval: boolean }
  | { kind: 'status'; receipt: string; result?: Status }

function useAction() {
  const mutation = useMutation({
    mutationFn: (action: () => Promise<void>) => action(),
    retry: false,
    gcTime: 0,
    meta: { errorToast: false },
  })
  const { t } = useTranslation()
  const error = mutation.error && (
    <p className='text-destructive text-sm' role='alert'>
      {getServerErrorMessage(mutation.error, t('Request failed'))}
    </p>
  )
  return { run: mutation.mutate, pending: mutation.isPending, error }
}

function Proof(props: {
  invite: Resolution
  onVerified: (ticket: string) => void
}) {
  const { t } = useTranslation()
  const { run, pending, error } = useAction()
  const [email, setEmail] = useState('')
  const [sent, setSent] = useState('')
  const invite = props.invite
  const send = async () => {
    await inviteRequest('send-code', { ticket: invite.ticket, email })
    setSent(email)
  }
  const verify = async (data: FormData) => {
    const result = await inviteRequest<{ ticket: string }>('verify', {
      ticket: invite.ticket,
      key: data.get('key') ?? '',
      email,
      code: data.get('code') ?? '',
    })
    props.onVerified(result.ticket)
  }
  return (
    <form
      className='grid gap-4'
      onSubmit={(event) => {
        event.preventDefault()
        const data = new FormData(event.currentTarget)
        run(() => verify(data))
      }}
    >
      {(invite.mode === 'key' || invite.mode === 'code') && (
        <label>
          {invite.label ||
            (invite.mode === 'key' ? t('Verification key') : t('Claim code'))}
          <Input name='key' required autoComplete='off' />
        </label>
      )}
      {invite.email_required && (
        <>
          <label>
            {t('Email')}
            <Input
              type='email'
              required
              value={email}
              onChange={(event) => setEmail(event.target.value)}
            />
          </label>
          <div className='flex items-end gap-2'>
            <label className='min-w-0 flex-1'>
              {t('Verification code')}
              <Input name='code' required autoComplete='one-time-code' />
            </label>
            <Button
              type='button'
              variant='outline'
              disabled={pending || !email}
              onClick={() => run(send)}
            >
              {sent === email && email ? t('Resend') : t('Send code')}
            </Button>
          </div>
        </>
      )}
      {error}
      <Button type='submit' disabled={pending}>
        {t('Verify')}
      </Button>
    </form>
  )
}

function Account(props: {
  ticket: string
  approval: boolean
  onClaim: (result: Status & { receipt: string }) => void
}) {
  const { t } = useTranslation()
  const { run, pending, error } = useAction()
  const { status } = useStatus()
  const captcha = useTurnstile()
  const [widget, setWidget] = useState(0)
  const [checked, setChecked] = useState(false)
  const legal = status?.user_agreement_enabled || status?.privacy_policy_enabled
  const agreed = Boolean(status && (!legal || checked))
  async function submit(data: FormData) {
    try {
      props.onClaim(
        await inviteRequest<Status & { receipt: string }>(
          'claim',
          {
            ticket: props.ticket,
            username: data.get('username'),
            password: data.get('password'),
            agreed,
          },
          captcha.turnstileToken
        )
      )
    } finally {
      captcha.setTurnstileToken('')
      setWidget((value) => value + 1)
    }
  }
  return (
    <form
      className='grid gap-4'
      onSubmit={(event) => {
        event.preventDefault()
        if (!agreed || !captcha.validateTurnstile()) return
        const data = new FormData(event.currentTarget)
        run(() => submit(data))
      }}
    >
      <label>
        {t('Username')}
        <Input
          name='username'
          autoComplete='username'
          required
          maxLength={20}
        />
      </label>
      <div>
        <label htmlFor='invitation-password'>{t('Password')}</label>
        <PasswordInput
          id='invitation-password'
          name='password'
          autoComplete='new-password'
          minLength={8}
          maxLength={128}
          required
        />
      </div>
      <LegalConsent
        status={status}
        checked={checked}
        onCheckedChange={setChecked}
      />
      {captcha.isTurnstileEnabled && (
        <Turnstile
          key={widget}
          siteKey={captcha.turnstileSiteKey}
          onVerify={captcha.setTurnstileToken}
        />
      )}
      {error}
      <Button
        type='submit'
        disabled={
          !agreed ||
          pending ||
          (captcha.isTurnstileEnabled && !captcha.turnstileToken)
        }
      >
        {props.approval ? t('Apply') : t('Create an account')}
      </Button>
    </form>
  )
}

function Receipt(props: { receipt: string; result?: Status }) {
  const { t } = useTranslation()
  const { run, pending, error } = useAction()
  const [receipt, setReceipt] = useState(props.receipt)
  const [result, setResult] = useState(props.result)
  const statuses = {
    pending: t('Pending approval'),
    approved: t('Approved'),
    rejected: t('Rejected'),
    expired: t('Expired'),
    revoked: t('Revoked'),
  }
  return (
    <form
      className='grid gap-4'
      onSubmit={(event) => {
        event.preventDefault()
        run(async () =>
          setResult(await inviteRequest<Status>('status', { receipt }))
        )
      }}
    >
      <div className='flex items-end gap-2'>
        <label className='min-w-0 flex-1'>
          {t('Application receipt')}
          <Input
            required
            value={receipt}
            readOnly={Boolean(props.receipt)}
            onChange={(event) => {
              setReceipt(event.target.value)
              setResult(undefined)
            }}
            autoComplete='off'
          />
        </label>
        {props.receipt && (
          <div onClick={(event) => event.preventDefault()}>
            <CopyButton value={receipt} />
          </div>
        )}
      </div>
      {result && <p role='status'>{statuses[result.status]}</p>}
      {result?.reason && <p className='break-words'>{result.reason}</p>}
      {result?.status === 'approved' && (
        <a className='underline' href='/sign-in'>
          {t('Sign in')}
        </a>
      )}
      {error}
      {(!result || result.status === 'pending' || !props.receipt) && (
        <Button type='submit' disabled={pending}>
          {t('Check status')}
        </Button>
      )}
    </form>
  )
}

export function InvitePage() {
  const { t } = useTranslation()
  const [stage, setStage] = useState<Stage>({ kind: 'loading' })
  const { run, error } = useAction()
  const started = useRef(false)
  useLayoutEffect(() => {
    if (started.current) return
    started.current = true
    const secret = window.location.hash.slice(1)
    if (!secret) {
      setStage({ kind: 'status', receipt: '' })
      return
    }
    window.history.replaceState(
      window.history.state,
      '',
      window.location.pathname
    )
    run(async () => {
      const invite = await inviteRequest<Resolution>('resolve', { secret })
      if (needsProof(invite)) {
        setStage({ kind: 'proof', invite })
        return
      }
      const { ticket } = await inviteRequest<{ ticket: string }>('verify', {
        ticket: invite.ticket,
      })
      setStage({ kind: 'account', ticket, approval: invite.approval })
    })
  }, [run])
  return (
    <AuthLayout>
      <h2 className='text-2xl font-semibold'>{t('Invitation registration')}</h2>
      {error}
      {stage.kind === 'loading' && !error && <LoadingState />}
      {stage.kind === 'proof' && (
        <Proof
          invite={stage.invite}
          onVerified={(ticket) =>
            setStage({
              kind: 'account',
              ticket,
              approval: stage.invite.approval,
            })
          }
        />
      )}
      {stage.kind === 'account' && (
        <Account
          ticket={stage.ticket}
          approval={stage.approval}
          onClaim={(result) =>
            setStage({ kind: 'status', receipt: result.receipt, result })
          }
        />
      )}
      {stage.kind === 'status' && (
        <Receipt receipt={stage.receipt} result={stage.result} />
      )}
    </AuthLayout>
  )
}
