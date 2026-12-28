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
import { ChevronDown, Shield } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  SideDrawerSection,
  SideDrawerSectionHeader,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Field, FieldLabel } from '@/components/ui/field'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { cn } from '@/lib/utils'

import { DEFAULT_REDACTION_CONFIG } from '../lib/api-key-form'
import type { RedactionConfig } from '../types'
import { BuiltinRedactionRules } from './builtin-redaction-rules'
import { CustomRedactionRules } from './custom-redaction-rules'
import { RedactionScopes } from './redaction-scopes'
import { useRedactionEditor, type PreviewSegment } from './use-redaction-editor'

const sample = 'Email: alice@example.invalid'
const NO_HOOK_SCRIPT = 'none'
function renderPreviewSegments(segments: PreviewSegment[]) {
  let offset = 0
  return segments
    .filter((segment) => segment.text.length > 0)
    .map((segment) => {
      const start = offset
      offset += segment.text.length
      return segment.rule ? (
        <mark key={start} className='bg-accent text-accent-foreground'>
          {segment.text}
        </mark>
      ) : (
        <span key={start}>{segment.text}</span>
      )
    })
}
export function ApiKeyRedactionSection(
  input: Parameters<typeof useRedactionEditor>[0]
) {
  const { t } = useTranslation()
  const editor = useRedactionEditor(input)
  const {
    isOpen,
    setExpanded,
    enabled,
    activeRuleCount,
    props,
    id,
    guardrails,
    form,
    update,
    errors,
    config,
    ruleLabels,
    hookScripts,
    setText,
    invalidatePreview,
    text,
    pending,
    preview,
    hits,
    counts,
    segments,
    result,
  } = editor

  return (
    <SideDrawerSection>
      <Collapsible open={isOpen} onOpenChange={setExpanded}>
        <CollapsibleTrigger
          render={
            <button
              type='button'
              className='hover:bg-muted/40 flex w-full items-center gap-3 rounded-md py-1.5 text-left transition-colors'
            />
          }
        >
          <SideDrawerSectionHeader
            className='flex-1'
            icon={<Shield className='size-4' />}
            title={t('Request redaction')}
            description={t('Redact requests before forwarding')}
          />
          <Badge variant={enabled ? 'default' : 'outline'} className='shrink-0'>
            {enabled
              ? t('{{count}} rules', { count: activeRuleCount })
              : t('Disabled')}
          </Badge>
          <ChevronDown
            className={cn(
              'text-muted-foreground size-4 shrink-0 transition-transform',
              isOpen && 'rotate-180'
            )}
          />
        </CollapsibleTrigger>
        <CollapsibleContent className='space-y-4 pt-3'>
          {props.children}
          <div className={sideDrawerSwitchItemClassName()}>
            <div className='flex flex-col gap-0.5'>
              <FieldLabel htmlFor={`${id}-enable`} className='text-sm'>
                {t('Redact requests before forwarding')}
              </FieldLabel>
              <span className='text-muted-foreground text-xs'>
                {t(
                  'Replace personal info and credentials before upstream dispatch.'
                )}
              </span>
            </div>
            <Switch
              id={`${id}-enable`}
              checked={enabled}
              disabled={!enabled && !guardrails?.available}
              onCheckedChange={(checked) => {
                form.setValue('redaction_enabled', checked, {
                  shouldDirty: true,
                })
                if (checked && !form.getValues('redaction_config')) {
                  update(DEFAULT_REDACTION_CONFIG)
                }
              }}
            />
          </div>
          {guardrails?.available === false && (
            <p className='text-muted-foreground text-xs'>
              {t('Request redaction is currently unavailable')}
            </p>
          )}
          {enabled && (
            <div className='space-y-4'>
              {(errors?.strategy?.message ||
                errors?.scopes?.message ||
                errors?.builtin_rules?.message ||
                errors?.custom_rules?.message ||
                errors?.hook_script_key?.message ||
                errors?.restore_pii_in_response?.message) && (
                <ul
                  role='alert'
                  className='bg-destructive/10 text-destructive border-destructive/20 rounded-md border p-2.5 text-xs'
                >
                  {(
                    [
                      'strategy',
                      'scopes',
                      'builtin_rules',
                      'custom_rules',
                      'hook_script_key',
                      'restore_pii_in_response',
                    ] as const
                  ).map((field) => {
                    const message = errors?.[field]?.message
                    return message ? <li key={field}>{message}</li> : null
                  })}
                </ul>
              )}

              <div className='space-y-2'>
                <span className='text-sm font-medium'>
                  {t('Replacement style')}
                </span>
                <RadioGroup
                  value={config.strategy}
                  onValueChange={(value) => {
                    const strategy = value as RedactionConfig['strategy']
                    update({
                      strategy,
                      restore_pii_in_response:
                        strategy === 'typed_placeholder' &&
                        config.restore_pii_in_response,
                    })
                  }}
                  className='grid gap-2 sm:grid-cols-3'
                >
                  {(
                    [
                      [
                        'typed_placeholder',
                        t('Typed placeholder'),
                        '<EMAIL_1>',
                      ],
                      ['mask', t('Fixed mask'), '[REDACTED]'],
                      ['hmac_short', t('Short fingerprint'), '<EMAIL#a93f>'],
                    ] as const
                  ).map(([strategy, label, example]) => (
                    <label
                      key={strategy}
                      htmlFor={`${id}-${strategy}`}
                      className={cn(
                        'flex cursor-pointer flex-col gap-1 rounded-lg border p-2.5 transition-colors',
                        config.strategy === strategy
                          ? 'border-primary bg-primary/5'
                          : 'hover:bg-muted/40'
                      )}
                    >
                      <div className='flex items-center gap-2'>
                        <RadioGroupItem
                          value={strategy}
                          id={`${id}-${strategy}`}
                        />
                        <span className='text-xs font-medium'>{label}</span>
                      </div>
                      <code className='text-muted-foreground ps-6 text-[11px]'>
                        {example}
                      </code>
                    </label>
                  ))}
                </RadioGroup>
              </div>

              <BuiltinRedactionRules editor={editor} />

              <CustomRedactionRules editor={editor} />

              <RedactionScopes editor={editor} />

              <Field>
                <FieldLabel htmlFor={`${id}-hook`} className='text-xs'>
                  {t('Hook script for extra matches')}
                </FieldLabel>
                <Select
                  name='redaction_hook_script'
                  items={[
                    { value: NO_HOOK_SCRIPT, label: t('None') },
                    ...hookScripts.global.map((script) => ({
                      value: script,
                      label: script,
                    })),
                    ...hookScripts.user.map((hook) => ({
                      value: `user:${hook.id}`,
                      label: hook.name,
                    })),
                  ]}
                  value={config.hook_script_key ?? NO_HOOK_SCRIPT}
                  onValueChange={(value) => {
                    if (value === null) return
                    update({
                      hook_script_key: value === NO_HOOK_SCRIPT ? '' : value,
                    })
                  }}
                >
                  <SelectTrigger
                    id={`${id}-hook`}
                    className='w-full text-xs'
                    aria-invalid={!!errors?.hook_script_key?.message}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent alignItemWithTrigger={false}>
                    <SelectGroup>
                      <SelectItem value={NO_HOOK_SCRIPT}>
                        {t('None')}
                      </SelectItem>
                    </SelectGroup>
                    {hookScripts.global.length > 0 && (
                      <SelectGroup>
                        <SelectLabel>{t('System scripts')}</SelectLabel>
                        {hookScripts.global.map((script) => (
                          <SelectItem key={script} value={script}>
                            {script}
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    )}
                    {hookScripts.user.length > 0 && (
                      <SelectGroup>
                        <SelectLabel>{t('My scripts')}</SelectLabel>
                        {hookScripts.user.map((hook) => (
                          <SelectItem key={hook.id} value={`user:${hook.id}`}>
                            {hook.name}
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    )}
                  </SelectContent>
                </Select>
                {errors?.hook_script_key?.message ? (
                  <p className='text-destructive text-xs'>
                    {errors.hook_script_key.message}
                  </p>
                ) : (
                  <p className='text-muted-foreground text-xs'>
                    {t('Detected data is redacted with the request.')}
                  </p>
                )}
              </Field>

              <Field className='bg-muted/20 rounded-lg border p-3'>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <FieldLabel
                    htmlFor={`${id}-preview`}
                    className='text-xs font-medium'
                  >
                    {t('Preview sample')}
                  </FieldLabel>
                  <div className='flex flex-wrap gap-1.5'>
                    <Button
                      type='button'
                      variant='ghost'
                      size='xs'
                      onClick={() => {
                        setText(sample)
                        invalidatePreview()
                      }}
                    >
                      {t('Use sample')}
                    </Button>
                    <Button
                      type='button'
                      variant='secondary'
                      size='xs'
                      disabled={!text || pending}
                      onClick={() => void preview()}
                    >
                      {t('Preview redaction')}
                    </Button>
                  </div>
                </div>
                <Textarea
                  id={`${id}-preview`}
                  rows={2}
                  value={text}
                  maxLength={8192}
                  autoComplete='off'
                  className='bg-background min-h-14 text-xs'
                  onChange={(event) => {
                    setText(event.target.value)
                    invalidatePreview()
                  }}
                />
                <output
                  className='text-xs break-words whitespace-pre-wrap'
                  aria-live='polite'
                >
                  {hits !== null && (
                    <span className='mb-1 block font-medium'>
                      {t('Redaction matches: {{count}}', { count: hits })}
                    </span>
                  )}
                  {hits !== null && (
                    <span className='text-muted-foreground mb-1 block'>
                      {Object.entries(counts).map(([rule, count]) => (
                        <span key={rule} className='me-3'>
                          {rule === 'custom'
                            ? t('Custom RE2 rules')
                            : (ruleLabels[rule as keyof typeof ruleLabels] ??
                              rule)}
                          : {count}
                        </span>
                      ))}
                    </span>
                  )}
                  {hits !== null && segments.length > 0
                    ? renderPreviewSegments(segments)
                    : result}
                </output>
              </Field>
            </div>
          )}
        </CollapsibleContent>
      </Collapsible>
    </SideDrawerSection>
  )
}
