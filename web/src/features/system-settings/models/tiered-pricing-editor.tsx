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
import { Plus } from 'lucide-react'
import { memo } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { USD_PRICING_CURRENCY } from '@/features/model-pricing/currency'
import {
  combineBillingExpr,
  createEmptyRuleGroup,
} from '@/features/pricing/lib/billing-expr'

import { CostEstimator } from './tiered-pricing-estimator'
import { LlmPromptHelper, RawExprEditor } from './tiered-pricing-expression'
import { PresetSection } from './tiered-pricing-presets'
import { RuleGroupCard } from './tiered-pricing-rule-group'
import {
  useTieredPricingDraft,
  type EditorMode,
  type TieredPricingEditorProps,
} from './use-tiered-pricing-draft'
import { VisualBillingDocumentEditor } from './visual-billing-document-editor'

export type { TieredPricingEditorProps } from './use-tiered-pricing-draft'
export const TieredPricingEditor = memo(function TieredPricingEditor(
  props: TieredPricingEditorProps
) {
  const { currency = USD_PRICING_CURRENCY, modelName } = props
  const { t } = useTranslation()
  const {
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
  } = useTieredPricingDraft(props)

  return (
    <div className='space-y-5' data-billing-invalid={invalidDraft || undefined}>
      <div className='grid gap-3 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-end'>
        <Field className='gap-2'>
          <FieldLabel>{t('Editor mode')}</FieldLabel>
          <Select
            items={[
              { value: 'visual', label: t('Visual editor') },
              { value: 'raw', label: t('Expression editor') },
            ]}
            value={editorMode}
            onValueChange={(value) => handleModeChange(value as EditorMode)}
          >
            <SelectTrigger
              aria-label={t('Editor mode')}
              className='w-full sm:w-56'
              size='sm'
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                <SelectItem value='visual'>{t('Visual editor')}</SelectItem>
                <SelectItem value='raw' disabled={invalidDraft}>
                  {t('Expression editor')}
                </SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
        </Field>
        {editorMode === 'raw' && (
          <div className='sm:pb-0.5'>
            <LlmPromptHelper modelName={modelName} />
          </div>
        )}
      </div>

      <p className='text-muted-foreground text-xs'>
        {t(
          'Raw expressions and presets use USD. Currency selection only converts visual price inputs and monetary previews.'
        )}
      </p>
      <PresetSection applyPreset={applyPreset} />

      <div className='bg-muted/30 space-y-3 rounded-md border p-3'>
        {editorMode === 'visual' && visualDocument && (
          <VisualBillingDocumentEditor
            document={visualDocument}
            currency={currency}
            issues={serialized && !serialized.ok ? serialized.issues : []}
            onChange={handleDocumentChange}
          />
        )}
        {editorMode === 'raw' && (
          <RawExprEditor exprString={rawExpr} onChange={handleRawChange} />
        )}
        {invalidDraft && (
          <p role='alert' className='text-destructive text-sm'>
            {t(
              'Complete the invalid fields before saving or switching modes. The last valid expression is preserved.'
            )}
          </p>
        )}

        {editorMode === 'visual' && (
          <div className='space-y-3 border-t pt-3'>
            <div className='space-y-1'>
              <h4 className='text-sm font-medium'>
                {t('Request rule pricing')}
              </h4>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'When conditions match, the final price is multiplied by X. Multiple matches multiply together; values < 1 act as discounts.'
                )}
              </p>
            </div>

            {ruleExpr && !canUseVisualRules ? (
              <Alert>
                <AlertDescription className='text-xs'>
                  {t(
                    'This expression is too complex for the visual editor. Please switch to expression mode to edit.'
                  )}
                </AlertDescription>
              </Alert>
            ) : (
              <>
                {requestRuleGroups.map((group, groupIndex) => (
                  <RuleGroupCard
                    // eslint-disable-next-line react/no-array-index-key -- Parsed editor rows have no IDs; preserve input identity while their editable labels and values change.
                    key={groupIndex}
                    group={group}
                    index={groupIndex}
                    onChange={(next) => {
                      const updated = [...requestRuleGroups]
                      updated[groupIndex] = next
                      handleRuleGroupsChange(updated)
                    }}
                    onRemove={() =>
                      handleRuleGroupsChange(
                        requestRuleGroups.filter((_, i) => i !== groupIndex)
                      )
                    }
                  />
                ))}
                <Button
                  variant='outline'
                  size='sm'
                  className='h-9 w-36 justify-center'
                  onClick={() =>
                    handleRuleGroupsChange([
                      ...requestRuleGroups,
                      createEmptyRuleGroup(),
                    ])
                  }
                >
                  <Plus className='mr-2 h-4 w-4' />
                  {t('Add rule group')}
                </Button>
              </>
            )}
          </div>
        )}
      </div>

      <CostEstimator
        effectiveExpr={effectiveExpr}
        fullExpr={
          editorMode === 'raw'
            ? rawExpr
            : combineBillingExpr(effectiveExpr, ruleExpr)
        }
        currency={currency}
      />
    </div>
  )
})
