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

type GuideRow = { key: string; zh: string; en: string }

const INFO_ROWS: GuideRow[] = [
  { key: 'request_id', zh: '本次请求的编号', en: 'Id of this request' },
  { key: 'model', zh: '请求使用的模型', en: 'Model the request names' },
  { key: 'group', zh: '请求所在的分组', en: 'Group the request runs in' },
  { key: 'path', zh: '请求地址', en: 'Request path' },
  { key: 'method', zh: '请求方法', en: 'HTTP method' },
  {
    key: 'stream',
    zh: '是否要求流式返回',
    en: 'Whether the client asked for a stream',
  },
  {
    key: 'hook',
    zh: '命中的管理员脚本名',
    en: 'Administrator script that matched',
  },
  { key: 'token_group', zh: 'API Key 的分组', en: 'Group of the API key' },
  { key: 'token_id', zh: 'API Key 的编号', en: 'Id of the API key' },
  { key: 'token_name', zh: 'API Key 的名称', en: 'Name of the API key' },
  {
    key: 'has_tools',
    zh: '请求是否带了工具',
    en: 'Whether the request declared tools',
  },
  {
    key: 'tool_names',
    zh: '声明的工具名（最多 32 个）',
    en: 'Declared tool names, up to 32',
  },
  {
    key: 'context_chars',
    zh: '对话文本长度',
    en: 'Characters of conversation text',
  },
  {
    key: 'has_images',
    zh: '是否带了图片',
    en: 'Whether the request carried images',
  },
  {
    key: 'has_audio',
    zh: '是否带了音频',
    en: 'Whether the request carried audio',
  },
  { key: 'protocol', zh: '请求使用的协议', en: 'Wire protocol of the request' },
]

const TROUBLE_ROWS: GuideRow[] = [
  {
    key: 'compile',
    zh: '保存时报语法错误和行号',
    en: 'The save reports a syntax error and its line',
  },
  {
    key: 'entry',
    zh: '脚本没有定义入口函数，脚本按失败跳过',
    en: 'No entry function is defined, so the script is skipped',
  },
  {
    key: 'result',
    zh: '返回结构不合法，请求按放行处理',
    en: 'The answer is not the expected shape; the request passes',
  },
  {
    key: 'timeout',
    zh: '脚本超时，请求按放行处理',
    en: 'The script timed out; the request passes',
  },
  {
    key: 'memory',
    zh: '脚本超出内存上限，请求按放行处理',
    en: 'The script ran out of memory; the request passes',
  },
  {
    key: 'respond',
    zh: '直接回复被拒绝，管理员没有开启该能力',
    en: 'Reply directly was refused because an administrator has not enabled it',
  },
  {
    key: 'model',
    zh: '改写模型被拒绝，新模型不在 Key 或分组的可用范围内',
    en: 'Model rewrite was refused because the new model is outside the key or group limits',
  },
]

function InfoTable() {
  const { t } = useTranslation()
  return (
    <div className='overflow-x-auto'>
      <table className='w-full text-sm'>
        <thead>
          <tr className='border-b text-start'>
            <th className='py-2 pe-4 text-start font-medium'>{t('Field')}</th>
            <th className='py-2 text-start font-medium'>
              {t('hooksGuide.info.meaning', { defaultValue: 'Meaning' })}
            </th>
          </tr>
        </thead>
        <tbody>
          {INFO_ROWS.map((row) => (
            <tr key={row.key} className='border-b last:border-0'>
              <td className='py-2 pe-4 font-mono text-xs'>{row.key}</td>
              <td className='text-muted-foreground py-2'>
                {t(`hooksGuide.info.${row.key}`, { defaultValue: row.zh })}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function TroubleTable() {
  const { t } = useTranslation()
  return (
    <div className='overflow-x-auto'>
      <table className='w-full text-sm'>
        <tbody>
          {TROUBLE_ROWS.map((row) => (
            <tr key={row.key} className='border-b last:border-0'>
              <td className='py-2 pe-4'>
                {t(`hooksGuide.trouble.${row.key}`, { defaultValue: row.zh })}
              </td>
              <td className='text-muted-foreground py-2'>
                {t(`hooksGuide.trouble.${row.key}.fix`, {
                  defaultValue: row.en,
                })}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export function HookInfoTable() {
  return <InfoTable />
}

export function HookTroubleshootingTable() {
  return <TroubleTable />
}
