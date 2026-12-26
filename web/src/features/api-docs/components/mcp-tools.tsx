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

import { DocsCode } from './docs-code'

const tools = [
  {
    name: 'web_search',
    permission: 'tools-search',
    args: { query: 'Go context', count: 5 },
    fields: 'query · count? (1–20)',
    output: 'results[] → title, url, snippet',
  },
  {
    name: 'web_fetch',
    permission: 'tools-fetch',
    args: {
      url: 'https://go.dev/',
      offset: 0,
      max_chars: 4000,
      include_links: false,
    },
    fields: 'url · offset? · max_chars? (1–400000) · include_links?',
    output:
      'content[0].text · structuredContent → title, url, final_url, truncated, total_chars, next_offset, outline',
  },
  {
    name: 'safeguard_classifier',
    permission: 'tools-safeguard',
    args: {
      tool_uses: [
        { id: 'read', name: 'read_file', input: { path: 'README.md' } },
      ],
      transcript: [{ role: 'user', text: 'Read README.md' }],
    },
    fields: 'tool_uses[] · transcript? · permission_mode? · guidance?',
    output:
      'flagged, verdicts[id] → flagged, explanation · status, backend, model, elapsed_ms',
  },
]

export function McpTools() {
  const { t } = useTranslation()
  return (
    <div className='divide-y rounded-lg border'>
      {tools.map((tool) => (
        <details key={tool.name} className='group min-w-0 p-4'>
          <summary className='cursor-pointer font-mono text-sm font-semibold break-all'>
            {tool.name}
          </summary>
          <div className='mt-3 grid gap-3 text-sm'>
            <p>
              {t('Permissions')} · <code>{tool.permission}</code>
            </p>
            {tool.name === 'safeguard_classifier' && (
              <p>{t('apiDocs.safeguard.enabled')}</p>
            )}
            <p>
              {t('Parameters')} · <code>{tool.fields}</code>
            </p>
            <p>
              {t('Result')} · <code>{tool.output}</code>
            </p>
            <DocsCode
              title='tools/call'
              copyLabel={t('Copy')}
              code={JSON.stringify(
                {
                  jsonrpc: '2.0',
                  id: 3,
                  method: 'tools/call',
                  params: { name: tool.name, arguments: tool.args },
                },
                null,
                2
              )}
            />
          </div>
        </details>
      ))}
    </div>
  )
}
