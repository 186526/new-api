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

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'

import type { MetadataSyncField } from '../../types'
import { ModelSelectionStep } from './model-selection-step'
import { useMetadataSync, REASON_LABELS } from './use-metadata-sync'

const FIELD_LABELS: Record<MetadataSyncField, string> = {
  description: 'Description',
  icon: 'Icon',
  tags: 'Tags',
  vendor: 'Vendor',
  endpoints: 'Custom endpoints',
  name_rule: 'Match Type',
  status: 'Model square visibility',
}
const STEPS = [
  'Select models',
  'Preview fields',
  'Confirm changes',
  'Sync results',
]
export function SyncWizardDialog(input: Parameters<typeof useMetadataSync>[0]) {
  const { t } = useTranslation()
  const editor = useMetadataSync(input)
  const {
    props,
    busy,
    selected,
    step,
    hiddenSelectedCount,
    setStep,
    preview,
    updates,
    apply,
    setPreview,
    setSelection,
    selection,
    changedFieldCount,
    selectedFieldCount,
    chooseAllFields,
    chooseField,
    impact,
    display,
    vendors,
  } = editor

  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => !busy && props.onOpenChange(open)}
      title={t('Sync model metadata')}
      description={t(
        'Review every addition and overwrite before applying. Pricing, channels, and group access are not changed.'
      )}
      contentClassName='sm:max-w-5xl'
      contentHeight='min(68vh, 720px)'
      showCloseButton={!busy}
      footer={
        <>
          <div className='text-muted-foreground mr-auto min-w-0 text-sm'>
            <p>{t('{{count}} selected models', { count: selected.length })}</p>
            {step === 0 && hiddenSelectedCount > 0 && (
              <p className='text-xs'>
                {t('{{count}} selected outside the current filters', {
                  count: hiddenSelectedCount,
                })}
              </p>
            )}
          </div>
          <Button
            variant='outline'
            disabled={busy}
            onClick={() => props.onOpenChange(false)}
          >
            {t('Close')}
          </Button>
          {step > 0 && step < 3 && (
            <Button
              variant='outline'
              disabled={busy}
              onClick={() => setStep(step - 1)}
            >
              {t('Back')}
            </Button>
          )}
          {step < 2 && (
            <Button
              disabled={
                busy ||
                !preview ||
                (step === 0 ? selected.length === 0 : updates.length === 0)
              }
              onClick={() => setStep(step + 1)}
            >
              {step === 0
                ? t('Preview selected changes')
                : t('Review confirmation')}
            </Button>
          )}
          {step === 2 && (
            <Button
              disabled={busy || updates.length === 0}
              onClick={() => apply.mutate(updates)}
            >
              {busy
                ? t('Applying...')
                : t('Apply {{count}} model changes', { count: updates.length })}
            </Button>
          )}
        </>
      }
    >
      <ol
        className='mb-5 grid grid-cols-2 gap-2 sm:grid-cols-4'
        aria-label={t('Sync steps')}
      >
        {STEPS.map((label, index) => (
          <li
            key={label}
            aria-current={step === index ? 'step' : undefined}
            className={
              step === index
                ? 'border-primary bg-primary/5 rounded-lg border p-2 text-sm font-medium'
                : 'text-muted-foreground rounded-lg border p-2 text-sm'
            }
          >
            {index + 1}. {t(label)}
          </li>
        ))}
      </ol>
      {step === 0 && <ModelSelectionStep editor={editor} />}
      {step === 1 && (
        <div className='space-y-5'>
          <div className='space-y-3'>
            {selected.some((item) => item.kind === 'create') && (
              <p className='text-muted-foreground text-sm'>
                {t(
                  'New models: all metadata shown below will be imported automatically. No selection is needed.'
                )}
              </p>
            )}
            {changedFieldCount > 0 && (
              <>
                <p className='text-muted-foreground text-sm'>
                  {t(
                    'Existing models: select fields to replace their current values with the values on the right. Unselected fields stay unchanged.'
                  )}
                </p>
                <div className='flex flex-wrap items-center gap-2'>
                  <Button
                    variant='outline'
                    size='sm'
                    className='h-auto min-h-7 max-w-full py-1.5 whitespace-normal'
                    disabled={busy || selectedFieldCount === changedFieldCount}
                    onClick={() => chooseAllFields(true)}
                  >
                    {t('Select all changed fields')}
                  </Button>
                  <Button
                    variant='ghost'
                    size='sm'
                    className='h-auto min-h-7 max-w-full py-1.5 whitespace-normal'
                    disabled={busy || selectedFieldCount === 0}
                    onClick={() => chooseAllFields(false)}
                  >
                    {t('Clear field selection')}
                  </Button>
                  <p className='text-muted-foreground text-xs' role='status'>
                    {t('{{selected}} of {{total}} changed fields selected', {
                      selected: selectedFieldCount,
                      total: changedFieldCount,
                    })}
                  </p>
                </div>
              </>
            )}
          </div>
          {selected.map((item) => (
            <section key={item.model_name} className='space-y-2'>
              <h3 className='font-mono text-sm font-semibold break-all'>
                {item.model_name} · {t(REASON_LABELS[item.kind])}
              </h3>
              <StaticDataTable
                data={item.fields}
                columns={[
                  {
                    id: 'select',
                    header: t('Apply'),
                    cell: (field) => (
                      <Checkbox
                        aria-label={t('Apply {{field}} for {{name}}', {
                          field: t(FIELD_LABELS[field.field]),
                          name: item.model_name,
                        })}
                        checked={
                          item.kind === 'create' ||
                          selection[item.model_name].includes(field.field)
                        }
                        disabled={item.kind === 'create'}
                        onCheckedChange={(checked) =>
                          chooseField(
                            item.model_name,
                            field.field,
                            Boolean(checked)
                          )
                        }
                      />
                    ),
                  },
                  {
                    id: 'field',
                    header: t('Field'),
                    cell: (field) => (
                      <div className='w-44 max-w-60 space-y-1 whitespace-normal'>
                        <span>{t(FIELD_LABELS[field.field])}</span>
                        {impact(field.field) && (
                          <p className='text-warning text-xs'>
                            {impact(field.field)}
                          </p>
                        )}
                      </div>
                    ),
                  },
                  {
                    id: 'local',
                    header: t('Current value'),
                    cell: (field) => (
                      <pre className='max-h-32 max-w-64 overflow-auto text-xs break-words whitespace-pre-wrap'>
                        {item.kind === 'create'
                          ? '—'
                          : display(field.field, field.local)}
                      </pre>
                    ),
                  },
                  {
                    id: 'upstream',
                    header: t('Change To'),
                    cell: (field) => (
                      <pre className='max-h-32 max-w-64 overflow-auto text-xs break-words whitespace-pre-wrap'>
                        {display(field.field, field.upstream)}
                      </pre>
                    ),
                  },
                ]}
              />
            </section>
          ))}
        </div>
      )}
      {step === 2 && (
        <div className='space-y-4'>
          <p className='text-sm'>
            {t(
              'Only the changes listed here will be committed. If any write fails, none of these changes are applied.'
            )}
          </p>
          <StaticDataTable
            data={updates}
            columns={[
              {
                id: 'model',
                header: t('Model'),
                cell: (item) => (
                  <span className='font-mono text-sm'>{item.model_name}</span>
                ),
              },
              {
                id: 'action',
                header: t('Planned action'),
                cell: (item) =>
                  item.create
                    ? t('Create metadata')
                    : t('Update selected fields'),
              },
              {
                id: 'fields',
                header: t('Fields'),
                cell: (item) =>
                  item.fields.map((field) => t(FIELD_LABELS[field])).join(', '),
              },
            ]}
          />
          <p className='text-sm'>
            {t('New vendors')}: {vendors.join(', ') || t('None')}
          </p>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Importing metadata does not add channels, enable model access, or configure prices.'
            )}
          </p>
          {apply.isError && (
            <ErrorState
              description={
                apply.error instanceof Error
                  ? apply.error.message
                  : t('Metadata sync failed')
              }
              action={
                <Button
                  variant='outline'
                  onClick={() => {
                    setStep(0)
                    setPreview(null)
                    setSelection({})
                    apply.reset()
                  }}
                >
                  {t('Preview again')}
                </Button>
              }
            />
          )}
        </div>
      )}
      {step === 3 && apply.data && (
        <div className='space-y-4' role='status'>
          <h3 className='font-semibold'>{t('Metadata sync completed')}</h3>
          <p>
            {t(
              '{{created}} models created, {{updated}} models updated, {{vendors}} vendors created.',
              {
                created: apply.data.created_models.length,
                updated: apply.data.updated_models.length,
                vendors: apply.data.created_vendors.length,
              }
            )}
          </p>
          <StaticDataTable
            data={[
              ...apply.data.created_models.map((name) => ({
                name,
                result: t('Create metadata'),
              })),
              ...apply.data.updated_models.map((item) => ({
                name: item.model_name,
                result: item.fields
                  .map((field) => t(FIELD_LABELS[field]))
                  .join(', '),
              })),
            ]}
            columns={[
              { id: 'model', header: t('Model'), cell: (item) => item.name },
              {
                id: 'result',
                header: t('Applied changes'),
                cell: (item) => item.result,
              },
            ]}
          />
          <p className='text-sm'>
            {t('New vendors')}:{' '}
            {apply.data.created_vendors.join(', ') || t('None')}
          </p>
        </div>
      )}
    </Dialog>
  )
}
