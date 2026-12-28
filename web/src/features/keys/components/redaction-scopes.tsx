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
import { ChevronDown } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { sideDrawerSwitchItemClassName } from '@/components/drawer-layout'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Field, FieldLabel } from '@/components/ui/field'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { cn } from '@/lib/utils'

import type { useRedactionEditor } from './use-redaction-editor'

export function RedactionScopes({
  editor,
}: {
  editor: ReturnType<typeof useRedactionEditor>
}) {
  const { t } = useTranslation()
  const {
    advancedOpen,
    setAdvancedOpen,
    id,
    config,
    update,
    guardrails,
    errors,
  } = editor
  return (
    <Collapsible open={advancedOpen} onOpenChange={setAdvancedOpen}>
      <div className='rounded-lg border px-3 py-2'>
        <CollapsibleTrigger
          render={
            <button
              type='button'
              className='flex w-full items-center justify-between py-1 text-left text-xs font-medium'
            />
          }
        >
          <span>{t('Scopes, allowlist & response restore')}</span>
          <ChevronDown
            className={cn(
              'text-muted-foreground size-3.5 transition-transform',
              advancedOpen && 'rotate-180'
            )}
          />
        </CollapsibleTrigger>
        <CollapsibleContent className='space-y-3 pt-2.5'>
          <div className='space-y-1.5'>
            <span className='text-muted-foreground text-xs font-medium'>
              {t('Request fields')}
            </span>
            <div className='flex flex-wrap gap-3'>
              {(
                [
                  ['user_messages', t('User messages')],
                  ['tool_io', t('Tool inputs and outputs')],
                  ['system_prompt', t('System prompt')],
                  ['assistant_messages', t('Assistant messages')],
                  ['tool_definitions', t('Tool definitions')],
                ] as const
              ).map(([scope, label]) => (
                <label
                  key={scope}
                  htmlFor={`${id}-${scope}`}
                  className='flex cursor-pointer items-center gap-2 text-xs'
                >
                  <Checkbox
                    id={`${id}-${scope}`}
                    checked={config.scopes[scope]}
                    onCheckedChange={(checked) =>
                      update({
                        scopes: {
                          ...config.scopes,
                          [scope]: !!checked,
                        },
                      })
                    }
                  />
                  <span>{label}</span>
                </label>
              ))}
            </div>
          </div>

          <div className={sideDrawerSwitchItemClassName()}>
            <div className='flex flex-col gap-0.5'>
              <FieldLabel htmlFor={`${id}-restore`} className='text-xs'>
                {t('Restore supported personal information in responses')}
              </FieldLabel>
              <span
                id={`${id}-restore-help`}
                className='text-muted-foreground text-[11px]'
              >
                {guardrails?.allow_response_restore
                  ? t(
                      'Only supported personal information is restored. Credentials are never restored.'
                    )
                  : t('Response restoration is currently unavailable')}
              </span>
            </div>
            <Switch
              id={`${id}-restore`}
              aria-describedby={`${id}-restore-help`}
              checked={config.restore_pii_in_response}
              disabled={
                !config.restore_pii_in_response &&
                (config.strategy !== 'typed_placeholder' ||
                  !guardrails?.allow_response_restore)
              }
              onCheckedChange={(checked) =>
                update({ restore_pii_in_response: checked })
              }
            />
          </div>

          <Field>
            <FieldLabel htmlFor={`${id}-allowlist`} className='text-xs'>
              {t('Allowlist, one entry per line')}
            </FieldLabel>
            <Textarea
              key={id}
              id={`${id}-allowlist`}
              rows={2}
              defaultValue={config.allowlist.join('\n')}
              aria-invalid={!!errors?.allowlist?.message}
              aria-describedby={
                errors?.allowlist?.message ? `${id}-allowlist-error` : undefined
              }
              spellCheck={false}
              autoComplete='off'
              className='min-h-14 text-xs'
              onChange={(event) =>
                update({
                  allowlist: event.target.value.split('\n').filter(Boolean),
                })
              }
            />
            {errors?.allowlist?.message && (
              <p
                id={`${id}-allowlist-error`}
                className='text-destructive text-xs'
              >
                {errors.allowlist.message}
              </p>
            )}
          </Field>
        </CollapsibleContent>
      </div>
    </Collapsible>
  )
}
