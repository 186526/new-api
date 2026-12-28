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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'

import {
  readAdmin,
  useAdminAction,
  writeAdmin,
  type Catalog,
  type Policy,
  type Version,
} from './admin-api'

const empty: Policy = {
  name: '',
  description: '',
  note: '',
  quota: 0,
  group: 'default',
  plan_ids: [],
  language: '',
  sidebar_modules: '',
  billing_preference: '',
}

export function TemplatePanel(props: {
  catalog: Catalog
  version?: Version
  select: (id: number) => void
}) {
  const { t } = useTranslation()
  const [source, setSource] = useState('')
  const [draft, setDraft] = useState(props.version?.policy ?? empty)
  const [plans, setPlans] = useState(draft.plan_ids?.join(',') ?? '')
  const [duplicate, setDuplicate] = useState(false)
  const action = useAdminAction()
  const template = props.catalog.templates.find(
    (item) => item.id === props.version?.template_id
  )
  const [enabled, setEnabled] = useState(template?.enabled ?? true)
  const current = props.catalog.versions.find(
    (version) => version.id === template?.version_id
  )
  const token = draft.token
  const update = (patch: Partial<Policy>) =>
    setDraft((previous) => ({ ...previous, ...patch }))
  function extract() {
    action.mutate(async () => {
      const policy = await readAdmin<Policy>('account-templates', {
        user_id: source,
      })
      setDraft(policy)
      setPlans(policy.plan_ids?.join(',') ?? '')
      setDuplicate(true)
    })
  }
  function save() {
    action.mutate(async () => {
      const policy = {
        ...draft,
        plan_ids: plans.trim()
          ? plans
              .trim()
              .split(/[\s,]+/)
              .map(Number)
          : [],
      }
      const version = await writeAdmin<Version>('account-templates', {
        id: duplicate ? 0 : template?.id,
        policy,
        enabled,
      })
      props.select(version.id)
    })
  }
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault()
        save()
      }}
    >
      <fieldset
        disabled={action.isPending}
        className='grid gap-3 sm:grid-cols-2'
      >
        <div className='flex items-end gap-2 sm:col-span-2'>
          <label>
            {t('User ID')}
            <Input
              type='number'
              min={1}
              value={source}
              onChange={(event) => setSource(event.target.value)}
            />
          </label>
          <Button
            type='button'
            disabled={Number(source) <= 0}
            variant='outline'
            onClick={extract}
          >
            {t('Extract settings')}
          </Button>
        </div>
        {current && props.version && current.id !== props.version.id && (
          <details className='sm:col-span-2'>
            <summary>
              {t('Changes')} v{current.id} → v{props.version.id}
            </summary>
            {[
              ...new Set([
                ...Object.keys(current.policy),
                ...Object.keys(draft),
              ]),
            ].map((key) => {
              const field = key as keyof Policy
              const before = JSON.stringify(current.policy[field])
              const after = JSON.stringify(draft[field])
              if (before === after) return null
              return (
                <p className='font-mono text-xs break-all' key={key}>
                  {key} · {before} → {after}
                </p>
              )
            })}
          </details>
        )}
        <label>
          {t('Name')}
          <Input
            required
            maxLength={100}
            value={draft.name}
            onChange={(event) => update({ name: event.target.value })}
          />
        </label>
        <label>
          {t('Description')}
          <Input
            value={draft.description}
            onChange={(event) => update({ description: event.target.value })}
          />
        </label>
        <label>
          {t('Quota')}
          <Input
            type='number'
            min={0}
            required
            value={draft.quota}
            onChange={(event) => update({ quota: Number(event.target.value) })}
          />
        </label>
        <label>
          {t('Group')}
          <Input
            required
            value={draft.group}
            onChange={(event) => update({ group: event.target.value })}
          />
        </label>
        <label>
          {t('Subscription plan IDs')}
          <Input
            value={plans}
            placeholder='1, 2'
            pattern='[0-9, ]*'
            onChange={(event) => setPlans(event.target.value)}
          />
        </label>
        <label>
          {t('Language')}
          <NativeSelect
            className='w-full'
            value={draft.language}
            onChange={(event) => update({ language: event.target.value })}
          >
            {['', 'zh', 'zh-TW', 'en', 'fr', 'ja', 'ru', 'vi'].map((code) => (
              <NativeSelectOption key={code} value={code}>
                {code || t('Default')}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </label>
        <label>
          {t('Sidebar modules')} · JSON
          <Textarea
            value={draft.sidebar_modules}
            onChange={(event) =>
              update({ sidebar_modules: event.target.value })
            }
          />
        </label>
        <label>
          {t('Remarks')}
          <Textarea
            value={draft.note}
            onChange={(event) => update({ note: event.target.value })}
          />
        </label>
        <label>
          {t('Billing preference')}
          <NativeSelect
            className='w-full'
            value={draft.billing_preference}
            onChange={(event) =>
              update({ billing_preference: event.target.value })
            }
          >
            {Object.entries({
              '': t('Default'),
              wallet_first: t('Wallet first'),
              wallet_only: t('Wallet only'),
              subscription_first: t('Subscription first'),
              subscription_only: t('Subscription only'),
            }).map(([value, label]) => (
              <NativeSelectOption key={value} value={value}>
                {label}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </label>
        <label className='flex items-center gap-2'>
          <Checkbox
            checked={Boolean(token)}
            onCheckedChange={(value) =>
              update({
                token: value
                  ? {
                      name: 'default',
                      group: '',
                      models: '',
                      days: 0,
                      quota: 0,
                      unlimited: false,
                    }
                  : undefined,
              })
            }
          />
          {t('Create API key')}
        </label>
        {token && (
          <div className='grid gap-3 rounded-md border p-3 sm:col-span-2 sm:grid-cols-2'>
            <label>
              {t('Key name')}
              <Input
                value={token.name}
                maxLength={30}
                required
                onChange={(event) =>
                  update({ token: { ...token, name: event.target.value } })
                }
              />
            </label>
            <label>
              {t('Models')}
              <Input
                value={token.models}
                onChange={(event) =>
                  update({ token: { ...token, models: event.target.value } })
                }
              />
            </label>
            <label>
              {t('Group')}
              <Input
                value={token.group}
                onChange={(event) =>
                  update({ token: { ...token, group: event.target.value } })
                }
              />
            </label>
            <label>
              {t('Valid days')}
              <Input
                min={0}
                max={36500}
                type='number'
                value={token.days}
                onChange={(event) =>
                  update({
                    token: { ...token, days: Number(event.target.value) },
                  })
                }
              />
            </label>
            <label>
              {t('Quota')}
              <Input
                min={0}
                type='number'
                value={token.quota}
                disabled={token.unlimited}
                onChange={(event) =>
                  update({
                    token: { ...token, quota: Number(event.target.value) },
                  })
                }
              />
            </label>
            <label className='flex items-center gap-2'>
              <Checkbox
                checked={token.unlimited}
                onCheckedChange={(value) =>
                  update({ token: { ...token, unlimited: value } })
                }
              />
              {t('Unlimited')}
            </label>
          </div>
        )}
        <div className='flex flex-wrap items-center gap-3 sm:col-span-2'>
          <label className='flex items-center gap-2'>
            <Checkbox checked={enabled} onCheckedChange={setEnabled} />
            {t('Enabled')}
          </label>
          {template && (
            <label className='flex items-center gap-2'>
              <Checkbox checked={duplicate} onCheckedChange={setDuplicate} />
              {t('Save a copy')}
            </label>
          )}
          <Button type='submit'>{t('Save')}</Button>
        </div>
      </fieldset>
    </form>
  )
}
