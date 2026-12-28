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

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'

import { redactionRuleIDs } from '../types'
import type { useRedactionEditor } from './use-redaction-editor'

export function BuiltinRedactionRules({
  editor,
}: {
  editor: ReturnType<typeof useRedactionEditor>
}) {
  const { t } = useTranslation()
  const { update, secretRules, piiRules, id, config, ruleLabels } = editor
  return (
    <div className='space-y-2.5 rounded-lg border p-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <span className='text-sm font-medium'>{t('Redaction rules')}</span>
        <div className='flex flex-wrap gap-1.5'>
          <Button
            type='button'
            variant='outline'
            size='xs'
            onClick={() => update({ builtin_rules: [...redactionRuleIDs] })}
          >
            {t('All protection')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='xs'
            onClick={() =>
              update({
                builtin_rules: [...secretRules],
                restore_pii_in_response: false,
              })
            }
          >
            {t('Secrets only')}
          </Button>
          <Button
            type='button'
            variant='outline'
            size='xs'
            onClick={() => update({ builtin_rules: [...piiRules] })}
          >
            {t('Personal information only')}
          </Button>
        </div>
      </div>

      <div className='space-y-2'>
        <p className='text-muted-foreground text-xs font-medium'>
          {t('Personal information')}
        </p>
        <div className='grid grid-cols-1 gap-2 sm:grid-cols-2'>
          {piiRules.map((rule) => (
            <label
              key={rule}
              htmlFor={`${id}-${rule}`}
              className='hover:bg-muted/40 flex cursor-pointer items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs'
            >
              <Checkbox
                id={`${id}-${rule}`}
                checked={config.builtin_rules.includes(rule)}
                onCheckedChange={(checked) =>
                  update({
                    builtin_rules: checked
                      ? [...config.builtin_rules, rule]
                      : config.builtin_rules.filter((entry) => entry !== rule),
                  })
                }
              />
              <span>{ruleLabels[rule]}</span>
            </label>
          ))}
        </div>
      </div>

      <div className='space-y-2'>
        <p className='text-muted-foreground text-xs font-medium'>
          {t('Credentials & secrets')}
        </p>
        <div className='grid grid-cols-1 gap-2 sm:grid-cols-2'>
          {secretRules.map((rule) => (
            <label
              key={rule}
              htmlFor={`${id}-${rule}`}
              className='hover:bg-muted/40 flex cursor-pointer items-center gap-2 rounded-md border px-2.5 py-1.5 text-xs'
            >
              <Checkbox
                id={`${id}-${rule}`}
                checked={config.builtin_rules.includes(rule)}
                onCheckedChange={(checked) =>
                  update({
                    builtin_rules: checked
                      ? [...config.builtin_rules, rule]
                      : config.builtin_rules.filter((entry) => entry !== rule),
                  })
                }
              />
              <span>{ruleLabels[rule]}</span>
            </label>
          ))}
        </div>
      </div>
    </div>
  )
}
