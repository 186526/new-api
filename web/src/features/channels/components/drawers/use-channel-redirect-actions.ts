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
import { useCallback } from 'react'

import { REDIRECT_PANEL_MIN_VIEWPORT } from '../../hooks/use-redirect-panel-placement'
import {
  parseModelsString,
  formatModelsArray,
  mergeModelMappingPairs,
  type ModelMappingPair,
} from '../../lib'
import { isToolModel } from '../../lib/websearch-setting'
import type { ModelMappingBatchResult } from '../model-mapping-batch-dialog'
import type { ChannelDraft } from './use-channel-draft'
import type { ChannelModelOptions } from './use-channel-model-options'

export function useChannelRedirectActions(
  draft: ChannelDraft,
  modelOptions: ChannelModelOptions
) {
  const {
    setConfigurationSection,
    setMappingDraftRequest,
    mappingDraftTokenRef,
    setRedirectPanelOpen,
    redirectSyncModels,
    syncedAliasesRef,
    syncedTargetsRef,
    form,
  } = draft
  const { modelMappingGuardrail } = modelOptions

  const raiseMappingDraft = useCallback(
    (from: string, to: string, focus?: 'from' | 'to') => {
      mappingDraftTokenRef.current += 1
      setMappingDraftRequest({
        from,
        to,
        focus,
        token: mappingDraftTokenRef.current,
      })
    },
    [mappingDraftTokenRef, setMappingDraftRequest]
  )

  // Open a mapping row for a model the user picked elsewhere and hand focus to
  // the editor on the routing tab. Drafts are saved once both names are set.
  const requestMappingDraft = useCallback(
    (from: string, to: string) => {
      setConfigurationSection('routing')
      raiseMappingDraft(from, to)
    },
    [raiseMappingDraft, setConfigurationSection]
  )

  // Keep the model list in step with mappings edited from the redirect panel:
  // complete pairs publish the request name and hide the raw upstream name,
  // deleting a pair reverses that. The refs remember what this sync changed so
  // only its own additions and removals are undone.
  const syncModelsWithMapping = useCallback(
    (mapping: string) => {
      const aliasSet = new Set<string>()
      const targetSet = new Set<string>()
      let parsed: unknown
      try {
        parsed = JSON.parse(mapping.trim() || '{}')
      } catch {
        return
      }
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return
      for (const [from, to] of Object.entries(parsed)) {
        if (typeof to !== 'string' || !from.trim() || !to.trim()) continue
        if (isToolModel(from.trim())) continue
        aliasSet.add(from.trim())
        if (!isToolModel(to.trim())) targetSet.add(to.trim())
      }
      let models = parseModelsString(form.getValues('models') || '')
      models = models.filter(
        (model) =>
          !(syncedAliasesRef.current.has(model) && !aliasSet.has(model))
      )
      for (const target of syncedTargetsRef.current) {
        if (!targetSet.has(target) && !models.includes(target)) {
          models.push(target)
        }
      }
      models = models.filter((model) => !targetSet.has(model))
      for (const alias of aliasSet) {
        if (!models.includes(alias)) models.push(alias)
      }
      syncedAliasesRef.current = aliasSet
      syncedTargetsRef.current = targetSet
      form.setValue('models', formatModelsArray(models))
    },
    [form, syncedAliasesRef, syncedTargetsRef]
  )

  const applyMappingPairs = useCallback(
    (pairs: ModelMappingPair[], sync: boolean) => {
      const merged = mergeModelMappingPairs(
        form.getValues('model_mapping') || '',
        pairs
      )
      if (merged === null) return
      form.setValue('model_mapping', merged, { shouldDirty: true })
      if (sync) syncModelsWithMapping(merged)
    },
    [form, syncModelsWithMapping]
  )

  const handleBatchMappingApply = useCallback(
    (result: ModelMappingBatchResult) =>
      applyMappingPairs(result.pairs, result.syncModels),
    [applyMappingPairs]
  )

  const handlePanelMappingChange = useCallback(
    (value: string) => {
      form.setValue('model_mapping', value, { shouldDirty: true })
    },
    [form]
  )

  const handlePanelMappingCommit = useCallback(
    (value: string) => {
      if (redirectSyncModels) syncModelsWithMapping(value)
    },
    [redirectSyncModels, syncModelsWithMapping]
  )

  const openRedirectPanel = useCallback(() => {
    // Pre-existing mappings count as already synced, so opening the panel
    // never rewrites the model list on its own.
    const models = new Set(parseModelsString(form.getValues('models') || ''))
    const entries = modelMappingGuardrail.entries.filter(
      (entry) => !isToolModel(entry.source)
    )
    syncedAliasesRef.current = new Set(
      entries
        .filter((entry) => models.has(entry.source))
        .map((entry) => entry.source)
    )
    syncedTargetsRef.current = new Set(
      entries
        .filter(
          (entry) => !isToolModel(entry.target) && !models.has(entry.target)
        )
        .map((entry) => entry.target)
    )
    setRedirectPanelOpen(true)
  }, [
    form,
    modelMappingGuardrail.entries,
    syncedAliasesRef,
    syncedTargetsRef,
    setRedirectPanelOpen,
  ])

  const closeRedirectPanel = useCallback(() => {
    setRedirectPanelOpen(false)
  }, [setRedirectPanelOpen])

  // Open a draft without guessing or publishing a request name.
  const handleFetchedRedirect = useCallback(
    (model: string) => {
      if (window.innerWidth < REDIRECT_PANEL_MIN_VIEWPORT) {
        requestMappingDraft('', model)
        return
      }
      openRedirectPanel()
      raiseMappingDraft('', model, 'from')
    },
    [requestMappingDraft, openRedirectPanel, raiseMappingDraft]
  )

  return {
    requestMappingDraft,
    handleBatchMappingApply,
    handlePanelMappingChange,
    handlePanelMappingCommit,
    openRedirectPanel,
    closeRedirectPanel,
    handleFetchedRedirect,
  }
}
