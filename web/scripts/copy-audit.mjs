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
import fs from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

// Lists the interface copy this page shows to a reader: the labels and
// descriptions of form fields and sheets, and toast messages. The output is a
// CSV keyed by the page route so a writer can rewrite one page at a time.
const WEB_ROOT = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  '..'
)
const SRC_DIR = path.join(WEB_ROOT, 'src')
const OUTPUT = path.resolve(
  process.argv[2] ??
    path.join(
      process.env.BB_THREAD_STORAGE ?? process.env.RUNNER_TEMP ?? '/tmp',
      'copy-audit.csv'
    )
)
const SOURCE_EXTENSIONS = /\.(?:tsx?|jsx?)$/
const SKIPPED_DIRS = new Set(['__tests__', 'locales', '_reports'])
const COPY_COMPONENTS = new Set([
  'FormLabel',
  'FormDescription',
  'FieldDescription',
  'SheetDescription',
  'SheetTitle',
  'CardDescription',
])
const COPY_CALL =
  /\b(?:toast\.(?:success|error|info|warning|loading)|t)\(\s*(['"])((?:\\.|(?!\1).)*)\1/g
const COPY_PROPS =
  /\b(?:label|description|placeholder|title)=\{?\s*(['"])((?:\\.|(?!\1).)*)\1/g
// Words that name an internal mechanism rather than what the reader does. A
// hit marks the line for rewriting; it does not fail the check.
const JARGON = [
  '分类器',
  '载荷',
  '契约',
  '正文工具调用',
  '终端事件',
  '亲和缓存',
  '兜底',
  '预扣',
  '接口契约',
  '判定器',
]

async function* walk(directory) {
  for (const entry of await fs.readdir(directory, { withFileTypes: true })) {
    if (SKIPPED_DIRS.has(entry.name)) continue
    const full = path.join(directory, entry.name)
    if (entry.isDirectory()) yield* walk(full)
    else if (SOURCE_EXTENSIONS.test(entry.name)) yield full
  }
}

/** The page a component file belongs to, from its `features/<name>` folder. */
function routeOf(relative) {
  const parts = relative.split(path.sep)
  const feature = parts[0] === 'features' ? parts.at(1) : parts.at(0)
  const section = parts.at(-1).replace(SOURCE_EXTENSIONS, '')
  return `/${feature}/${section}`
}

function collectCopy(source) {
  const rows = []
  for (const component of COPY_COMPONENTS) {
    const open = new RegExp(`<${component}\\b`, 'g')
    let match
    while ((match = open.exec(source)) !== null) {
      const tag = source.slice(
        match.index,
        source.indexOf('>', match.index) + 1
      )
      for (const hit of tag.matchAll(COPY_PROPS)) rows.push(hit[2])
    }
  }
  for (const hit of source.matchAll(COPY_CALL)) rows.push(hit[2])
  return rows
}

function jargonIn(text) {
  return JARGON.filter((word) => text.includes(word))
}

const rows = []
for await (const file of walk(SRC_DIR)) {
  const relative = path.relative(SRC_DIR, file)
  const source = await fs.readFile(file, 'utf8')
  for (const text of collectCopy(source)) {
    rows.push({
      route: routeOf(relative),
      file: path.relative(WEB_ROOT, file),
      text,
      warnings: jargonIn(text).join(' '),
    })
  }
}

const escape = (value) => `"${value.replaceAll('"', '""')}"`
const csv = [
  ['route', 'file', 'text', 'warnings'],
  ...rows.map((row) => [row.route, row.file, row.text, row.warnings]),
]
  .map((line) => line.map(escape).join(','))
  .join('\n')
await fs.writeFile(OUTPUT, `${csv}\n`)
console.log(`copy audit: ${rows.length} strings -> ${OUTPUT}`)
