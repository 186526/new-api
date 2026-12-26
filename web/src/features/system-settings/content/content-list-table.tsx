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
import { Plus, Save, Trash2 } from 'lucide-react'
import { useId, useState, type ReactElement } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table/static/static-data-table'
import { StaticRowActions } from '@/components/data-table/static/static-row-actions'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'

import { SettingsSwitchField } from '../components/settings-form-layout'
import type { ContentList } from './use-content-list'

type ContentListTableProps<Item extends { id: number }> = {
  list: Omit<ContentList<Item>, 'upsert'>
  rows?: Item[]
  columns: StaticDataTableColumn<Item>[]
  onAdd: () => void
  onEdit: (item: Item) => void
  addLabel: string
  emptyContent: string
  deletePrompt: string
  batchPrompt: (count: number) => string
  deleted: string
  batchDeleted: (count: number) => string
}

export function ContentListTable<Item extends { id: number }>(
  props: ContentListTableProps<Item>
): ReactElement {
  const { t } = useTranslation()
  const switchId = useId()
  const list = props.list
  const rows = props.rows ?? list.items
  const [selected, setSelected] = useState(() => new Set<number>())
  const [deletion, setDeletion] = useState<number | 'batch' | null>(null)
  const selectedCount = rows.reduce(
    (count, row) => count + Number(selected.has(row.id)),
    0
  )

  function selectOne(id: number, checked: boolean): void {
    setSelected((previous) => {
      const next = new Set(previous)
      if (checked) next.add(id)
      else next.delete(id)
      return next
    })
  }

  function confirmDelete(): void {
    if (deletion === null) return
    const ids = deletion === 'batch' ? selected : new Set([deletion])
    list.remove(ids)
    if (deletion === 'batch') {
      setSelected(new Set())
      toast.success(props.batchDeleted(selectedCount))
    } else {
      selectOne(deletion, false)
      toast.success(props.deleted)
    }
    setDeletion(null)
  }

  return (
    <div className='space-y-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='flex flex-wrap items-center gap-2'>
          <Button onClick={props.onAdd} size='sm'>
            <Plus className='mr-2 h-4 w-4' />
            {props.addLabel}
          </Button>
          <Button
            onClick={() => setDeletion('batch')}
            size='sm'
            variant='destructive'
            disabled={!selectedCount}
          >
            <Trash2 className='mr-2 h-4 w-4' />
            {t('Delete (')}
            {selectedCount})
          </Button>
          <Button
            onClick={list.save}
            size='sm'
            variant='secondary'
            disabled={!list.hasChanges || list.pending}
          >
            <Save className='mr-2 h-4 w-4' />
            {list.pending ? t('Saving...') : t('Save Settings')}
          </Button>
        </div>
        <SettingsSwitchField
          controlId={switchId}
          disabled={list.pending}
          checked={list.enabled}
          onCheckedChange={list.toggle}
          label={t('Enabled')}
          className='py-0'
        />
      </div>
      <StaticDataTable
        data={rows}
        getRowKey={(row) => row.id}
        emptyContent={props.emptyContent}
        columns={[
          {
            id: 'select',
            className: 'w-12',
            header: (
              <Checkbox
                aria-label={t('Select all')}
                checked={rows.length > 0 && selectedCount === rows.length}
                onCheckedChange={(checked) =>
                  setSelected(new Set(checked ? rows.map((row) => row.id) : []))
                }
              />
            ),
            cell: (row) => (
              <Checkbox
                aria-label={t('Select row')}
                checked={selected.has(row.id)}
                onCheckedChange={(checked) => selectOne(row.id, checked)}
              />
            ),
          },
          ...props.columns,
          {
            id: 'actions',
            header: t('Actions'),
            cell: (row) => (
              <StaticRowActions
                editLabel={t('Edit')}
                deleteLabel={t('Delete')}
                menuLabel={t('Open menu')}
                onEdit={() => props.onEdit(row)}
                onDelete={() => setDeletion(row.id)}
              />
            ),
          },
        ]}
      />
      <ConfirmDialog
        open={deletion !== null}
        onOpenChange={(open) => {
          if (!open) setDeletion(null)
        }}
        title={t('Are you sure?')}
        desc={
          deletion === 'batch'
            ? props.batchPrompt(selectedCount)
            : props.deletePrompt
        }
        confirmText={t('Delete')}
        destructive
        handleConfirm={confirmDelete}
      />
    </div>
  )
}
