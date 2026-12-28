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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'

import { previewUpstreamDiff, syncUpstream } from '../../api'
import type {
  MetadataSyncCandidate,
  MetadataSyncField,
  MetadataSyncPreview,
  MetadataSyncSelection,
  SyncLocale,
} from '../../types'

const PAGE_SIZE = 20
export const REASON_LABELS = {
  create: 'New metadata',
  update: 'Metadata changes',
  unchanged: 'No changes',
  blocked: 'Metadata sync disabled',
  missing_upstream: 'Not found upstream',
  missing_vendor: 'Upstream vendor missing',
}
export function isMetadataSyncable(item: MetadataSyncCandidate) {
  return item.kind === 'create' || item.kind === 'update'
}
export function useMetadataSync(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [locale, setLocale] = useState<SyncLocale>('zh')
  const [preview, setPreview] = useState<MetadataSyncPreview | null>(null)
  const [scope, setScope] = useState('site')
  const [search, setSearch] = useState('')
  const [onlySyncable, setOnlySyncable] = useState(false)
  const [step, setStep] = useState(0)
  const [page, setPage] = useState(0)
  const [selection, setSelection] = useState<
    Record<string, MetadataSyncField[]>
  >({})
  const load = useMutation({
    onMutate: () => {
      setPreview(null)
      setSelection({})
      setStep(0)
      setPage(0)
    },
    mutationFn: async () => {
      const response = await previewUpstreamDiff({ locale })
      if (!response.success || !response.data) {
        throw createServerError(response, t('Failed to preview metadata'))
      }
      return response.data
    },
    onSuccess: (data) => {
      setPreview(data)
    },
    onError: (error) => handleServerError(error),
  })

  const apply = useMutation({
    mutationFn: async (selections: MetadataSyncSelection[]) => {
      if (!preview) throw new Error(t('Preview metadata first'))
      const response = await syncUpstream({
        locale: preview.source.locale,
        source_version: preview.source.version,
        selections,
      })
      if (!response.success || !response.data) {
        throw createServerError(response, t('Metadata sync failed'))
      }
      return response.data
    },
    onSuccess: async () => {
      await Promise.all(
        ['models', 'vendors', 'pricing'].map((key) =>
          queryClient.invalidateQueries({ queryKey: [key] })
        )
      )
      setStep(3)
    },
    onError: (error) => handleServerError(error),
  })

  useEffect(() => {
    if (props.open) {
      setPreview(null)
      setSelection({})
      setStep(0)
      setSearch('')
      setPage(0)
      setScope('site')
      setOnlySyncable(false)
      load.reset()
      apply.reset()
    }
    // Reset only when the dialog opens; mutation objects change on each render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.open])

  const filteredCandidates = useMemo(() => {
    const keyword = search.trim().toLowerCase()
    return (preview?.candidates ?? []).filter(
      (item) =>
        (scope === 'catalog' || item.scope === 'site') &&
        item.model_name.toLowerCase().includes(keyword)
    )
  }, [preview, scope, search])
  const syncableCandidates = useMemo(
    () => filteredCandidates.filter(isMetadataSyncable),
    [filteredCandidates]
  )
  const candidates = useMemo(
    () =>
      onlySyncable
        ? syncableCandidates
        : [
            ...syncableCandidates,
            ...filteredCandidates.filter((item) => !isMetadataSyncable(item)),
          ],
    [filteredCandidates, syncableCandidates, onlySyncable]
  )
  const visibleNames = useMemo(
    () => new Set(candidates.map((item) => item.model_name)),
    [candidates]
  )
  const pageCount = Math.max(1, Math.ceil(candidates.length / PAGE_SIZE))
  const currentPage = Math.min(page, pageCount - 1)
  const pageCandidates = candidates.slice(
    currentPage * PAGE_SIZE,
    (currentPage + 1) * PAGE_SIZE
  )
  const pageSyncable = pageCandidates.filter(isMetadataSyncable)
  const pageSelectedCount = pageSyncable.filter((item) =>
    Object.hasOwn(selection, item.model_name)
  ).length
  const selected = useMemo(
    () =>
      (preview?.candidates ?? []).filter((item) =>
        Object.hasOwn(selection, item.model_name)
      ),
    [preview, selection]
  )
  const hiddenSelectedCount = selected.filter(
    (item) => !visibleNames.has(item.model_name)
  ).length
  const selectedExistingModels = selected.filter(
    (item) => item.kind === 'update'
  )
  const changedFieldCount = selectedExistingModels.reduce(
    (total, item) => total + item.fields.length,
    0
  )
  const selectedFieldCount = selectedExistingModels.reduce(
    (total, item) => total + selection[item.model_name].length,
    0
  )
  const updates: MetadataSyncSelection[] = selected
    .filter(
      (item) => item.kind === 'create' || selection[item.model_name].length > 0
    )
    .map((item) => ({
      model_name: item.model_name,
      record_version: item.record_version,
      create: item.kind === 'create',
      fields:
        item.kind === 'create'
          ? item.fields.map((field) => field.field)
          : selection[item.model_name],
    }))
  const vendors = [
    ...new Set(
      selected
        .filter(
          (item) =>
            item.kind === 'create' ||
            selection[item.model_name].includes('vendor')
        )
        .map((item) => item.vendor_to_create)
        .filter(Boolean)
    ),
  ]
  const busy = load.isPending || apply.isPending
  const chooseModels = (items: MetadataSyncCandidate[], checked: boolean) =>
    setSelection((previous) => {
      const eligible = items.filter(isMetadataSyncable)
      if (checked) {
        return {
          ...previous,
          ...Object.fromEntries(
            eligible.map((item) => [
              item.model_name,
              Object.hasOwn(previous, item.model_name)
                ? previous[item.model_name]
                : [],
            ])
          ),
        }
      }
      const next = { ...previous }
      for (const item of eligible) {
        delete next[item.model_name]
      }
      return next
    })
  const chooseField = (
    name: string,
    field: MetadataSyncField,
    checked: boolean
  ) =>
    setSelection((previous) => ({
      ...previous,
      [name]: checked
        ? [...previous[name], field]
        : previous[name].filter((value) => value !== field),
    }))
  const chooseAllFields = (checked: boolean) =>
    setSelection((previous) => {
      const next = { ...previous }
      for (const item of selectedExistingModels) {
        next[item.model_name] = checked
          ? item.fields.map((field) => field.field)
          : []
      }
      return next
    })
  const impact = (field: MetadataSyncField) => {
    if (field === 'name_rule') {
      return t(
        'Changes which model names inherit this metadata. Prices are not inherited.'
      )
    }
    if (field === 'status') {
      return t(
        'Changes visibility in the model square. Channel status and existing API access are unchanged.'
      )
    }
    if (field === 'endpoints') {
      return t(
        'Changes declared endpoint types and custom paths shown to users.'
      )
    }
    return ''
  }
  const display = (field: MetadataSyncField, value: string | number) => {
    if (field === 'status') {
      return value === 1 ? t('Shown') : t('Not shown')
    }
    if (field === 'name_rule') {
      return (
        [t('Exact'), t('Prefix'), t('Contains'), t('Suffix')][Number(value)] ??
        String(value)
      )
    }
    return String(value || '—')
  }
  return {
    props,
    busy,
    selected,
    step,
    hiddenSelectedCount,
    setStep,
    preview,
    updates,
    apply,
    locale,
    setLocale,
    setPreview,
    setSelection,
    setPage,
    load,
    scope,
    setScope,
    search,
    setSearch,
    onlySyncable,
    setOnlySyncable,
    filteredCandidates,
    syncableCandidates,
    chooseModels,
    candidates,
    pageCandidates,
    pageSyncable,
    pageSelectedCount,
    selection,
    currentPage,
    pageCount,
    changedFieldCount,
    selectedFieldCount,
    chooseAllFields,
    chooseField,
    impact,
    display,
    vendors,
  }
}
