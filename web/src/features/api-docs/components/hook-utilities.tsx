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

import { HookCode } from './hook-code'

const UTILITY_ROWS: [string, string, string][] = [
  ['hookUtils.sha256(text)', 'Hex SHA-256 of UTF-8 text', 'Both'],
  ['hookUtils.base64_encode(text)', 'Base64 of UTF-8 text', 'Both'],
  ['hookUtils.base64_decode(text)', 'Text of a Base64 string', 'Both'],
  ['hookUtils.hmac_sha256(text, key)', 'Hex HMAC-SHA256', 'Administrator'],
  ['hookUtils.uuid()', 'A random UUID v4', 'Administrator'],
  ['hookUtils.kv.get(key)', 'Stored value, or undefined', 'Administrator'],
  [
    'hookUtils.kv.set(key, value, { ttl_ms })',
    'true when stored',
    'Administrator',
  ],
  ['hookUtils.kv.delete(key)', 'true when a key was removed', 'Administrator'],
]

export function HookUtilities() {
  const { t } = useTranslation()
  return (
    <>
      <p className='text-muted-foreground'>
        {t('hooksGuide.utils.body', {
          defaultValue:
            'A script may not import a library, so the gateway hands it a small set of helpers. Values are read and returned as text; a user script sees sha256, base64_encode and base64_decode only.',
        })}
      </p>
      <div className='overflow-x-auto'>
        <table className='w-full text-sm'>
          <thead>
            <tr className='border-b'>
              <th className='py-2 pe-4 text-start font-medium'>
                {t('hooksGuide.utils.call', { defaultValue: 'Call' })}
              </th>
              <th className='py-2 pe-4 text-start font-medium'>
                {t('hooksGuide.utils.result', { defaultValue: 'Result' })}
              </th>
              <th className='py-2 text-start font-medium'>
                {t('hooksGuide.utils.scope', { defaultValue: 'Available to' })}
              </th>
            </tr>
          </thead>
          <tbody>
            {UTILITY_ROWS.map(([call, result, scope]) => (
              <tr key={call} className='border-b last:border-0'>
                <td className='py-2 pe-4 font-mono text-xs'>{call}</td>
                <td className='text-muted-foreground py-2 pe-4'>
                  {t(result, { defaultValue: result })}
                </td>
                <td className='text-muted-foreground py-2'>
                  {t(scope, { defaultValue: scope })}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p>{t('hooksGuide.tools')}</p>
      <HookCode
        title='hook.ts'
        code={`request.on({family:'conversation'}).where(it => it.messages?.[0]?.content === 'Go docs')
  .addHook(async (_,ctx) => {
    const hits = await ctx.tools.search({query:'Go documentation'})
    ctx.state.sources = hits.results.slice(0, 3)
  })`}
      />
      <HookCode
        title='fingerprint.ts'
        code={`request.on({family:'conversation'}).addHook((it,ctx) => {
  const messages = it.messages ?? []
  const last = messages[messages.length - 1]?.content ?? ''
  return {
    action: 'rewrite',
    headers: { 'X-Hook-Fingerprint': [hookUtils.sha256(String(last))] }
  }
})`}
      />
      <p className='text-muted-foreground'>
        {t('hooksGuide.utils.kv', {
          defaultValue:
            'hookUtils.kv holds at most 4096 keys and 4 KiB per value, expires each entry after at most one hour, lives inside one process and empties on restart. A globalThis value a script writes is not shared between instances; use hookUtils.kv instead.',
        })}
      </p>
      <p className='text-muted-foreground'>
        {t('hooksGuide.utils.config', {
          defaultValue:
            'An administrator may add a read-only JSON value to the Hook setting as config; it reaches every administrator script as __hookConfig and is undefined when the setting has none.',
        })}
      </p>
      <HookCode
        title='config.ts'
        code={`request.on({family:'conversation'}).addHook((it,ctx) => {
  const blocked = ctx.config?.blocked_tools
  if (Array.isArray(blocked) && ctx.request.tool_names?.some((name) => blocked.includes(name))) {
    return { action: 'reject', status: 403, message: 'That tool is not available.' }
  }
  return { action: 'pass' }
})`}
      />
    </>
  )
}
