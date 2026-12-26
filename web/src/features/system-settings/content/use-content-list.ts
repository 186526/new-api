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
import { useEffect, useMemo, useState } from 'react'

import { useUpdateOption } from '../hooks/use-update-option'
import type { ContentSettings } from '../types'

type ListItem = { id: number }
type ListOptions = {
  data: string
  enabled: boolean
  dataKey: keyof ContentSettings
  enabledKey: keyof ContentSettings
}

function parseItems<Item extends ListItem>(data: string): Item[] {
  try {
    const rows: unknown = JSON.parse(data || '[]')
    if (!Array.isArray(rows)) return []
    if (rows.some((row) => row === null || typeof row !== 'object')) return []
    return rows.map((item: Item, index) => ({
      ...item,
      id: item.id || index + 1,
    }))
  } catch (error) {
    if (error instanceof SyntaxError) return []
    throw error
  }
}

export type ContentList<Item extends ListItem, Values = Omit<Item, 'id'>> = {
  items: Item[]
  enabled: boolean
  pending: boolean
  hasChanges: boolean
  upsert: (values: Values, current: Item | null) => void
  remove: (ids: ReadonlySet<number>) => void
  save: () => void
  toggle: (enabled: boolean) => void
}

export function useContentList<Values extends object>(
  options: ListOptions
): ContentList<Values & ListItem, Values> {
  type Item = Values & ListItem
  const update = useUpdateOption()
  const initial = useMemo(() => parseItems<Item>(options.data), [options.data])
  const [draft, setDraft] = useState<Item[] | null>(null)
  const [saved, setSaved] = useState(initial)
  const [enabled, setEnabled] = useState(options.enabled)
  const items = draft ?? saved
  useEffect(() => setSaved(initial), [initial])
  useEffect(() => setEnabled(options.enabled), [options.enabled])

  function upsert(values: Values, current: Item | null): void {
    if (current) {
      setDraft(
        items.map((item) =>
          item.id === current.id ? { ...item, ...values } : item
        )
      )
      return
    }
    const id =
      items.reduce((maximum, item) => Math.max(maximum, item.id), 0) + 1
    setDraft([...items, { ...values, id }])
  }

  function save(): void {
    update.mutate(
      { key: options.dataKey, value: JSON.stringify(items) },
      {
        onSuccess: () => {
          setSaved(items)
          setDraft((current) => (current === items ? null : current))
        },
      }
    )
  }

  function toggle(checked: boolean): void {
    update.mutate(
      { key: options.enabledKey, value: checked },
      {
        onSuccess: () => setEnabled(checked),
      }
    )
  }

  return {
    items,
    enabled,
    pending: update.isPending,
    hasChanges: draft !== null,
    upsert,
    save,
    toggle,
    remove: (ids) => setDraft(items.filter((item) => !ids.has(item.id))),
  }
}
