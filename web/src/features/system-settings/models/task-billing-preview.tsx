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

import { Badge } from '@/components/ui/badge'
import { Combobox } from '@/components/ui/combobox'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import {
  formatPricingAmount,
  type PricingCurrency,
} from '@/features/model-pricing/currency'
import {
  getTaskUsagePriceUnitLabelKey,
  getTaskUsageQuantityUnitLabelKey,
} from '@/features/pricing/lib/dynamic-price'
import {
  evaluateTaskVisualConfig,
  getTaskEnumFields,
  getTaskNumberFields,
  type TaskVisualConfig,
} from '@/features/pricing/lib/task-expr'
import {
  taskEnumLabel,
  taskPriceLabel,
  taskPricingConditions,
  taskUsageUnitLabel,
} from '@/features/pricing/lib/task-price-display'
import type {
  BillingUsageExample,
  BillingUsageSchema,
} from '@/features/pricing/types'

import { formatPricingNumber } from './pricing-format'

type TaskBillingPreviewProps = {
  currency?: PricingCurrency
  config: TaskVisualConfig | null
  requestRuleExpr: string
  sample: Record<string, number | string>
  usageSchema: BillingUsageSchema
  usageExamples?: BillingUsageExample[]
  onSampleChange: (field: string, value: number | string) => void
  onSampleReplace: (sample: Record<string, number | string>) => void
}

export function TaskBillingPreview(props: TaskBillingPreviewProps) {
  const { t, i18n } = useTranslation()
  const enumFields = getTaskEnumFields(props.usageSchema)
  const numberFields = getTaskNumberFields(props.usageSchema)
  const result = props.config
    ? evaluateTaskVisualConfig(props.config, props.sample, props.usageSchema)
    : null

  const formulaParts = (result?.parts ?? []).map((part) => {
    if (part.kind === 'constant') {
      return `${t('Additional charge')}: ${formatPricingAmount(part.amount, props.currency)}`
    }

    const definition = props.usageSchema[part.field ?? '']
    const quantityUnitKey = getTaskUsageQuantityUnitLabelKey(definition?.unit)
    const priceUnitKey = getTaskUsagePriceUnitLabelKey(definition?.unit)
    const quantityUnitLabel = taskUsageUnitLabel(
      definition,
      i18n.language,
      t(quantityUnitKey)
    )
    const priceUnitLabel = taskUsageUnitLabel(
      definition,
      i18n.language,
      t(priceUnitKey)
    )
    const quantityLabel =
      definition?.unit === 'second'
        ? `${formatPricingNumber(part.quantity)}${quantityUnitLabel}`
        : `${formatPricingNumber(part.quantity)} ${quantityUnitLabel}`
    return `${taskPriceLabel(definition?.description, part.field ?? '', i18n.language)}: ${quantityLabel} × ${formatPricingAmount(part.unitPrice ?? 0, props.currency)}/${priceUnitLabel}`
  })
  const formulaLeft =
    formulaParts.length > 0
      ? formulaParts.join(' + ')
      : formatPricingAmount(0, props.currency)
  const formula = `${formulaLeft} = ${formatPricingAmount(result?.total ?? 0, props.currency)}`

  return (
    <div className='bg-muted/30 flex flex-col gap-3 rounded-md border p-3'>
      <div className='flex flex-col gap-1'>
        <h4 className='text-sm font-medium'>{t('Cost calculator')}</h4>
        <p className='text-muted-foreground text-xs'>
          {t(
            'Enter sample usage to estimate the cost. Group and request multipliers are not included.'
          )}
          {props.requestRuleExpr ? (
            <> {t('Request rules apply on top of this amount.')}</>
          ) : null}
        </p>
      </div>
      {props.usageExamples && props.usageExamples.length > 0 ? (
        <Field className='gap-1.5'>
          <FieldLabel>{t('Example spec')}</FieldLabel>
          <Combobox
            options={props.usageExamples.map((example) => ({
              value: example.label,
              label: example.label,
            }))}
            value={
              props.usageExamples.find((example) =>
                Object.entries(example.facts).every(
                  ([field, value]) => props.sample[field] === value
                )
              )?.label ?? null
            }
            onValueChange={(label) => {
              const example = props.usageExamples?.find(
                (item) => item.label === label
              )
              if (example) props.onSampleReplace({ ...example.facts })
            }}
            className='w-full'
            placeholder={t('Example spec')}
          />
        </Field>
      ) : null}
      {enumFields.length + numberFields.length > 0 ? (
        <div className='grid gap-3 sm:grid-cols-2'>
          {enumFields.map(([field, definition]) => {
            const items = (definition.enum ?? []).map((value) => ({
              value,
              label: taskEnumLabel(definition, value, i18n.language),
            }))
            return (
              <Field key={field} className='gap-1.5'>
                <FieldLabel>
                  {taskPriceLabel(definition.description, field, i18n.language)}
                </FieldLabel>
                <Combobox
                  aria-label={taskPriceLabel(
                    definition.description,
                    field,
                    i18n.language
                  )}
                  options={items}
                  value={String(props.sample[field] ?? '')}
                  onValueChange={(value) =>
                    value !== null && props.onSampleChange(field, value)
                  }
                  className='w-full'
                />
              </Field>
            )
          })}
          {numberFields.map(([field, definition]) => (
            <Field key={field} className='gap-1.5'>
              <FieldLabel>
                {t('Usage · {{price}}', {
                  price: taskPriceLabel(
                    definition.description,
                    field,
                    i18n.language
                  ),
                })}
              </FieldLabel>
              <div className='flex items-center gap-2'>
                <Input
                  type='number'
                  aria-label={t('Usage · {{price}}', {
                    price: taskPriceLabel(
                      definition.description,
                      field,
                      i18n.language
                    ),
                  })}
                  min={0}
                  step={1}
                  value={props.sample[field] ?? 0}
                  onChange={(event) => {
                    const value = Number(event.target.value)
                    props.onSampleChange(
                      field,
                      Number.isFinite(value) && value >= 0 ? value : 0
                    )
                  }}
                  className='font-mono'
                />
                <span className='text-muted-foreground shrink-0 text-xs'>
                  {taskUsageUnitLabel(
                    definition,
                    i18n.language,
                    t(getTaskUsageQuantityUnitLabelKey(definition.unit))
                  )}
                </span>
              </div>
            </Field>
          ))}
        </div>
      ) : null}
      {result ? (
        <div className='border-primary/50 bg-primary/10 flex flex-col gap-2 rounded-md border p-3 text-sm'>
          <Badge variant='outline' className='text-xs'>
            {t('Current pricing conditions')}:{' '}
            {taskPricingConditions(
              enumFields.map(([field]) => ({
                field,
                value: String(props.sample[field] ?? ''),
              })),
              props.usageSchema,
              i18n.language,
              t
            ) || t('All requests')}
          </Badge>
          <code className='font-mono text-xs break-words'>{formula}</code>
        </div>
      ) : (
        <p className='text-muted-foreground text-xs'>
          {t('Preview is unavailable for custom expressions.')}
        </p>
      )}
    </div>
  )
}
