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
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import type { PricingCurrency } from '@/features/model-pricing/currency'
import {
  buildRequestRuleExpr,
  combineBillingExpr,
  splitBillingExprAndRequestRules,
  tryParseRequestRuleExpr,
  type RequestRuleGroup,
} from '@/features/pricing/lib/billing-expr'
import {
  parseVisualBillingDocument,
  serializeVisualBillingDocument,
  type VisualBillingDocument,
} from '@/features/pricing/lib/billing-expression/visual'
import {
  createDefaultVisualConfig,
  generateExprFromVisualConfig,
} from '@/features/pricing/lib/tier-expr'

import type { Preset } from './tiered-pricing-presets'

export type TieredPricingEditorProps = {
  currency?: PricingCurrency
  modelName?: string
  billingExpr: string
  requestRuleExpr: string
  onBillingExprChange: (next: string) => void
  onRequestRuleExprChange: (next: string) => void
}

export type EditorMode = 'visual' | 'raw'

function parseTierEditorDocument(source: string): VisualBillingDocument | null {
  return parseVisualBillingDocument(
    source || generateExprFromVisualConfig(createDefaultVisualConfig())
  )
}

export function useTieredPricingDraft({
  modelName,
  billingExpr: currentExpr,
  requestRuleExpr: currentRequestRuleExpr,
  onBillingExprChange,
  onRequestRuleExprChange,
}: TieredPricingEditorProps) {
  const { t } = useTranslation()
  const [visualDocument, setVisualDocument] =
    useState<VisualBillingDocument | null>(() =>
      parseTierEditorDocument(currentExpr)
    )
  const [editorMode, setEditorMode] = useState<EditorMode>(() =>
    visualDocument ? 'visual' : 'raw'
  )
  const [baseExpr, setBaseExpr] = useState(currentExpr)
  const [ruleExpr, setRuleExpr] = useState(currentRequestRuleExpr)
  const [rawExpr, setRawExpr] = useState(() =>
    combineBillingExpr(currentExpr, currentRequestRuleExpr)
  )
  const [requestRuleGroups, setRequestRuleGroups] = useState<
    RequestRuleGroup[]
  >(() => tryParseRequestRuleExpr(currentRequestRuleExpr) || [])
  const loadedModel = useRef(modelName)
  useEffect(() => {
    if (loadedModel.current === modelName) return
    loadedModel.current = modelName
    const document = parseTierEditorDocument(currentExpr)
    setVisualDocument(document)
    setEditorMode(document ? 'visual' : 'raw')
    setBaseExpr(currentExpr)
    setRuleExpr(currentRequestRuleExpr)
    setRawExpr(combineBillingExpr(currentExpr, currentRequestRuleExpr))
    setRequestRuleGroups(tryParseRequestRuleExpr(currentRequestRuleExpr) || [])
  }, [modelName, currentExpr, currentRequestRuleExpr])

  const serialized = useMemo(
    () =>
      visualDocument ? serializeVisualBillingDocument(visualDocument) : null,
    [visualDocument]
  )
  const invalidDraft = editorMode === 'visual' && serialized?.ok === false
  const canUseVisualRules =
    !ruleExpr || tryParseRequestRuleExpr(ruleExpr) !== null
  const effectiveExpr = baseExpr

  const handleDocumentChange = useCallback(
    (next: VisualBillingDocument) => {
      setVisualDocument(next)
      const result = serializeVisualBillingDocument(next)
      if (result.ok) {
        setBaseExpr(result.source)
        onBillingExprChange(result.source)
      }
    },
    [onBillingExprChange]
  )

  const handleRawChange = useCallback(
    (value: string) => {
      setRawExpr(value)
      const split = splitBillingExprAndRequestRules(value)
      setBaseExpr(split.billingExpr)
      setRuleExpr(split.requestRuleExpr)
      onBillingExprChange(split.billingExpr)
      onRequestRuleExprChange(split.requestRuleExpr)
    },
    [onBillingExprChange, onRequestRuleExprChange]
  )

  const handleModeChange = useCallback(
    (next: EditorMode) => {
      if (next === editorMode) return
      if (invalidDraft) return
      if (next === 'visual') {
        const document = parseTierEditorDocument(baseExpr)
        if (!document) {
          toast.error(
            t(
              'This expression cannot be edited visually without losing information.'
            )
          )
          return
        }
        setVisualDocument(document)
        setRequestRuleGroups(tryParseRequestRuleExpr(ruleExpr) || [])
      } else {
        setRawExpr(combineBillingExpr(baseExpr, ruleExpr))
      }
      setEditorMode(next)
    },
    [editorMode, invalidDraft, baseExpr, ruleExpr, t]
  )

  const applyPreset = useCallback(
    (preset: Preset) => {
      const groups = preset.requestRules || []
      const rules = buildRequestRuleExpr(groups)
      const document = parseTierEditorDocument(preset.expr)
      setRawExpr(combineBillingExpr(preset.expr, rules))
      setBaseExpr(preset.expr)
      setRuleExpr(rules)
      setVisualDocument(document)
      setEditorMode(document ? 'visual' : 'raw')
      setRequestRuleGroups(groups)
      onBillingExprChange(preset.expr)
      onRequestRuleExprChange(rules)
    },
    [onBillingExprChange, onRequestRuleExprChange]
  )

  const handleRuleGroupsChange = useCallback(
    (next: RequestRuleGroup[]) => {
      setRequestRuleGroups(next)
      const rules = buildRequestRuleExpr(next)
      setRuleExpr(rules)
      onRequestRuleExprChange(rules)
    },
    [onRequestRuleExprChange]
  )

  return {
    visualDocument,
    editorMode,
    ruleExpr,
    rawExpr,
    requestRuleGroups,
    serialized,
    invalidDraft,
    canUseVisualRules,
    effectiveExpr,
    handleDocumentChange,
    handleRawChange,
    handleModeChange,
    applyPreset,
    handleRuleGroupsChange,
  }
}
