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
import { spawnSync } from 'node:child_process'
import {
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { afterAll, beforeAll, describe, expect, it } from 'vitest'

type Fixture = {
  root: string
  locales: string
  src: string
  baseline: string
}

const WEB_ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const CHECK_SCRIPT = join(WEB_ROOT, 'scripts/sync-i18n.mjs')
const CACHE_LINE = 'Charges a batch once its output file is available.'
const BASE_TRANSLATION = {
  'Hello {{name}}': 'Hello {{name}}',
  'Save changes': 'Save changes',
  [CACHE_LINE]: CACHE_LINE,
}
const ZH_TRANSLATION = {
  'Hello {{name}}': '你好 {{name}}',
  'Save changes': '保存更改',
  [CACHE_LINE]: '输出文件可用后按批次扣费',
}
const CLEAN_BASELINE = { source: [], locales: {}, interpolation: [] }

let fixture: Fixture

type FixtureOptions = {
  en?: Record<string, unknown>
  zh?: Record<string, unknown>
  source?: Record<string, string>
  baseline?: unknown
  rawEn?: string
}

function writeFixture(name: string, options: FixtureOptions = {}) {
  const en = options.en ?? BASE_TRANSLATION
  const zh = options.zh ?? ZH_TRANSLATION
  const source = options.source ?? {
    'app.tsx': "export const view = t('Save changes')\n",
  }
  const root = mkdtempSync(join(tmpdir(), `new-api-i18n-${name}-`))
  const locales = join(root, 'locales')
  const src = join(root, 'src')
  mkdirSync(locales)
  mkdirSync(src)
  writeFileSync(
    join(locales, 'en.json'),
    options.rawEn ?? JSON.stringify({ translation: en }, null, 2)
  )
  writeFileSync(
    join(locales, 'zh.json'),
    JSON.stringify({ translation: zh }, null, 2)
  )
  const baseline = join(root, 'baseline.json')
  writeFileSync(
    baseline,
    JSON.stringify(options.baseline ?? CLEAN_BASELINE, null, 2)
  )
  for (const [relative, text] of Object.entries(source)) {
    const file = join(src, relative)
    mkdirSync(dirname(file), { recursive: true })
    writeFileSync(file, text)
  }
  return { root, locales, src, baseline }
}

function runCheck(target: Fixture) {
  return spawnSync(process.execPath, [CHECK_SCRIPT, '--check'], {
    cwd: WEB_ROOT,
    encoding: 'utf8',
    env: {
      ...process.env,
      I18N_LOCALES_DIR: target.locales,
      I18N_SRC_DIR: target.src,
      I18N_BASELINE: target.baseline,
    },
  })
}

beforeAll(() => {
  fixture = writeFixture('pass')
})

afterAll(() => {
  rmSync(fixture.root, { recursive: true, force: true })
})

describe('i18n check', () => {
  it('passes when source keys, locale structure and interpolation agree', () => {
    const result = runCheck(fixture)
    expect(result.stderr).toBe('')
    expect(result.stdout).toContain('0 new defects')
    expect(result.status).toBe(0)
  })

  it('folds members written outside "translation" without miscounting braces', () => {
    const rawEn = [
      '{',
      '  "translation": {',
      '    "Hello {{name}}": "Hello {{name}}",',
      '    "Save changes": "Save changes"',
      '  },',
      `  ${JSON.stringify(CACHE_LINE)}: ${JSON.stringify(CACHE_LINE)}`,
      '}',
      '',
    ].join('\n')
    const target = writeFixture('legacy', {
      en: BASE_TRANSLATION,
      rawEn,
    })
    try {
      const sync = spawnSync(process.execPath, [CHECK_SCRIPT], {
        cwd: WEB_ROOT,
        encoding: 'utf8',
        env: {
          ...process.env,
          I18N_LOCALES_DIR: target.locales,
          I18N_SRC_DIR: target.src,
          I18N_BASELINE: target.baseline,
        },
      })
      expect(sync.status).toBe(0)
      const folded = JSON.parse(
        readFileSync(join(target.locales, 'en.json'), 'utf8')
      )
      expect(Object.keys(folded)).toEqual(['translation'])
      expect(Object.keys(folded.translation)).toEqual([
        'Hello {{name}}',
        'Save changes',
        CACHE_LINE,
      ])
      expect(folded.translation[CACHE_LINE]).toBe(CACHE_LINE)
      expect(readFileSync(join(target.locales, 'en.json'), 'utf8')).toMatch(
        /\n$/
      )
      expect(runCheck(target).status).toBe(0)
    } finally {
      rmSync(target.root, { recursive: true, force: true })
    }
  })

  it('reports a source key missing from the base locale with file and line', () => {
    const target = writeFixture('source', {
      source: { 'components/card.tsx': "const title = t('Missing title')\n" },
    })
    try {
      const result = runCheck(target)
      expect(result.status).toBe(1)
      expect(result.stdout).toContain(
        'source components/card.tsx:1: "Missing title" is missing from en.json'
      )
      expect(result.stdout).toContain('1 source keys missing from en')
    } finally {
      rmSync(target.root, { recursive: true, force: true })
    }
  })

  it('reports a locale whose key set differs from the base locale', () => {
    const target = writeFixture('structure', {
      zh: {
        'Hello {{name}}': '你好 {{name}}',
        [CACHE_LINE]: '输出文件可用后按批次扣费',
      },
    })
    try {
      const result = runCheck(target)
      expect(result.status).toBe(1)
      expect(result.stdout).toContain(
        'zh: missing "Save changes" (Save changes)'
      )
      expect(result.stdout).toContain('1 locale structure')
    } finally {
      rmSync(target.root, { recursive: true, force: true })
    }
  })

  it('reports a locale value whose interpolation variables differ', () => {
    const target = writeFixture('interpolation', {
      zh: {
        'Hello {{name}}': '你好',
        'Save changes': '保存更改',
        [CACHE_LINE]: '输出文件可用后按批次扣费',
      },
    })
    try {
      const result = runCheck(target)
      expect(result.status).toBe(1)
      expect(result.stdout).toContain(
        'zh: "Hello {{name}}" uses {{none}} instead of {{name}}'
      )
      expect(result.stdout).toContain('1 interpolation')
    } finally {
      rmSync(target.root, { recursive: true, force: true })
    }
  })

  it('keeps a baselined defect from failing the check and reports it once fixed', () => {
    const interpolation = [
      {
        rule: 'interpolation',
        locale: 'zh',
        key: 'Hello {{name}}',
        expected: ['name'],
        actual: [],
      },
    ]
    const baselined = writeFixture('baselined', {
      zh: {
        'Hello {{name}}': '你好',
        'Save changes': '保存更改',
        [CACHE_LINE]: '输出文件可用后按批次扣费',
      },
      baseline: { source: [], locales: {}, interpolation },
    })
    try {
      const result = runCheck(baselined)
      expect(result.status).toBe(0)
      expect(result.stdout).toContain('0 new defects')
    } finally {
      rmSync(baselined.root, { recursive: true, force: true })
    }

    const fixed = writeFixture('baselined-fixed', {
      baseline: { source: [], locales: {}, interpolation },
    })
    try {
      const result = runCheck(fixed)
      expect(result.status).toBe(1)
      expect(result.stdout).toContain('1 stale baseline entries')
      expect(result.stdout).toContain(
        'baseline zh "Hello {{name}}" interpolation now matches'
      )
    } finally {
      rmSync(fixed.root, { recursive: true, force: true })
    }
  })
})
