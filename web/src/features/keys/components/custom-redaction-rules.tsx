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
import { Plus, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

import type { useRedactionEditor } from './use-redaction-editor'

export function CustomRedactionRules({
  editor,
}: {
  editor: ReturnType<typeof useRedactionEditor>
}) {
  const { t } = useTranslation()
  const { config, guardrails, update, form, id } = editor
  return (
    <div className='space-y-2.5 rounded-lg border p-3'>
      <div className='flex items-center justify-between gap-2'>
        <span className='text-sm font-medium'>{t('Custom RE2 rules')}</span>
        <Button
          type='button'
          variant='outline'
          size='xs'
          disabled={
            config.custom_rules.length >=
            (guardrails?.max_custom_rules_per_key ?? 0)
          }
          onClick={() =>
            update({
              custom_rules: [
                ...config.custom_rules,
                { id: crypto.randomUUID(), label: '', pattern: '' },
              ],
            })
          }
        >
          <Plus className='mr-1 size-3' aria-hidden='true' />
          {t('Add rule')}
        </Button>
      </div>
      {config.custom_rules.length > 0 && (
        <div className='space-y-2'>
          {config.custom_rules.map((rule, index) => {
            const labelError =
              form.formState.errors.redaction_config?.custom_rules?.[index]
                ?.label?.message
            const patternError =
              form.formState.errors.redaction_config?.custom_rules?.[index]
                ?.pattern?.message
            const replacementError =
              form.formState.errors.redaction_config?.custom_rules?.[index]
                ?.replacement?.message
            const rowError = labelError || patternError || replacementError
            return (
              <div key={rule.id} className='space-y-1'>
                <div className='grid grid-cols-1 gap-1.5 sm:grid-cols-[1fr_1.5fr_1fr_auto] sm:items-center'>
                  <Input
                    id={`${id}-${rule.id}-label`}
                    aria-label={t('Rule label')}
                    placeholder={t('Rule label')}
                    value={rule.label ?? ''}
                    spellCheck={false}
                    autoComplete='off'
                    aria-invalid={!!labelError}
                    className='h-8 text-xs'
                    onChange={(event) =>
                      update({
                        custom_rules: config.custom_rules.map(
                          (entry, position) =>
                            position === index
                              ? {
                                  ...entry,
                                  label: event.target.value,
                                }
                              : entry
                        ),
                      })
                    }
                  />
                  <Input
                    id={`${id}-${rule.id}-pattern`}
                    aria-label={t('RE2 pattern')}
                    placeholder={t('RE2 pattern')}
                    value={rule.pattern ?? ''}
                    spellCheck={false}
                    autoComplete='off'
                    aria-invalid={!!patternError}
                    className='h-8 font-mono text-xs'
                    onChange={(event) =>
                      update({
                        custom_rules: config.custom_rules.map(
                          (entry, position) =>
                            position === index
                              ? {
                                  ...entry,
                                  pattern: event.target.value,
                                }
                              : entry
                        ),
                      })
                    }
                  />
                  <Input
                    id={`${id}-${rule.id}-replacement`}
                    aria-label={t('Fixed replacement')}
                    placeholder={t('Fixed replacement')}
                    value={rule.replacement ?? ''}
                    spellCheck={false}
                    autoComplete='off'
                    aria-invalid={!!replacementError}
                    className='h-8 text-xs'
                    onChange={(event) =>
                      update({
                        custom_rules: config.custom_rules.map(
                          (entry, position) =>
                            position === index
                              ? {
                                  ...entry,
                                  replacement: event.target.value,
                                }
                              : entry
                        ),
                      })
                    }
                  />
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon-xs'
                    aria-label={`${t('Remove rule')} ${index + 1}`}
                    className='text-muted-foreground hover:text-destructive justify-self-end'
                    onClick={() =>
                      update({
                        custom_rules: config.custom_rules.filter(
                          (entry) => entry.id !== rule.id
                        ),
                      })
                    }
                  >
                    <Trash2 className='size-3.5' aria-hidden='true' />
                  </Button>
                </div>
                {rowError && (
                  <p className='text-destructive text-xs'>{rowError}</p>
                )}
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
