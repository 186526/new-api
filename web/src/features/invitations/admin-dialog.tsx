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

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useUpdateOption } from '@/features/system-settings/hooks/use-update-option'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { useAdminList, type Catalog } from './admin-api'
import { ImportPanel } from './import-panel'
import { IssuePanel } from './issue-panel'
import { ReviewPanel } from './review-panel'
import { TemplatePanel } from './template-panel'

export default function AdminDialog(props: { close: () => void }) {
  const { t } = useTranslation()
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.close()
      }}
      title={t('Manage invitations')}
      contentClassName='sm:max-w-3xl max-h-[90svh]'
    >
      <Workspace />
    </Dialog>
  )
}

function Workspace() {
  const { t } = useTranslation()
  const query = useAdminList<Catalog>('account-templates')
  const [versionId, select] = useState(0)
  const [batch, setBatch] = useState(0)
  const root = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const toggle = useUpdateOption()
  if (query.isPending) return <LoadingState />
  if (query.isError) return <ErrorState onRetry={() => void query.refetch()} />
  const catalog = query.data
  const version = catalog.versions.find((item) => item.id === versionId)
  return (
    <div className='grid gap-4 text-sm'>
      <label className='flex items-center gap-2'>
        <Switch
          checked={catalog.enabled}
          disabled={!root || toggle.isPending}
          onCheckedChange={(checked) =>
            toggle.mutate(
              { key: 'InvitationRegisterEnabled', value: String(checked) },
              { onSuccess: () => void query.refetch() }
            )
          }
        />
        {t('Invitation registration')}
      </label>
      <label>
        {t('Account template')}
        <NativeSelect
          value={versionId}
          onChange={(event) => select(Number(event.target.value))}
          className='w-full'
        >
          <NativeSelectOption value={0}>{t('New template')}</NativeSelectOption>
          {catalog.versions.map((item) => (
            <NativeSelectOption key={item.id} value={item.id}>
              {item.policy.name} · v{item.id}{' '}
              {catalog.templates.find(
                (template) => template.id === item.template_id
              )?.enabled
                ? ''
                : t('Disabled')}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      </label>
      <Tabs defaultValue='templates' className='min-w-0 gap-4'>
        <TabsList className='h-auto w-full flex-wrap'>
          <TabsTrigger value='templates'>{t('Templates')}</TabsTrigger>
          <TabsTrigger value='import'>{t('Pre-register')}</TabsTrigger>
          <TabsTrigger value='issue'>{t('Invitations')}</TabsTrigger>
          <TabsTrigger value='review'>{t('Pending approval')}</TabsTrigger>
        </TabsList>
        <TabsContent value='templates' keepMounted>
          <TemplatePanel
            key={versionId}
            version={version}
            catalog={catalog}
            select={select}
          />
        </TabsContent>
        <TabsContent value='import' keepMounted>
          <ImportPanel
            key={versionId}
            versionId={versionId}
            onBatch={setBatch}
          />
        </TabsContent>
        <TabsContent value='issue' keepMounted>
          <IssuePanel
            batch={batch}
            version={version}
            versions={catalog.versions}
          />
        </TabsContent>
        <TabsContent value='review'>
          <ReviewPanel versions={catalog.versions} />
        </TabsContent>
      </Tabs>
    </div>
  )
}
