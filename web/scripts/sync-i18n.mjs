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

// Paths default to this checkout; the environment overrides let the check tests
// run the real script against a temporary fixture tree.
const WEB_ROOT = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  '..'
)
const LOCALES_DIR = path.resolve(
  process.env.I18N_LOCALES_DIR ?? path.join(WEB_ROOT, 'src/i18n/locales')
)
const SRC_DIR = path.resolve(
  process.env.I18N_SRC_DIR ?? path.join(WEB_ROOT, 'src')
)
const BASELINE_PATH = path.resolve(
  process.env.I18N_BASELINE ?? path.join(WEB_ROOT, 'scripts/i18n-baseline.json')
)
const BASE_LOCALE = 'en' // the source language, and the only authority on the key set
const REPORTS_DIR = path.join(LOCALES_DIR, '_reports')
const CHECK_ARG = '--check'
const RECORD_CJK_ARG = '--record-cjk-baseline'
// Keys built at runtime (apiDocs.<protocol>.<field>) are not literal t() arguments.
const DYNAMIC_KEY_MARKERS = /…|\$\{/
const INTERPOLATION = /\{\{(\w+)\}\}/g
const UNNAMED_PLACEHOLDER = '(placeholder)'
const SKIPPED_SOURCE_DIRS = new Set([
  'node_modules',
  '__tests__',
  'locales',
  '_reports',
  '_extras',
])
const SOURCE_EXTENSIONS = /\.(?:tsx?|jsx?)$/
const STRUCTURE = 'structure'
const INTERPOLATION_RULE = 'interpolation'
const CJK_RULE = 'cjk'
// Two or more adjacent Han characters in a value of a non-Han locale mean the
// English source was copied straight from a Chinese translation. Single
// characters survive because place names and era labels stay in brand strings.
// A Japanese value legitimately mixes Han with kana, and Korean keeps a few
// symbols that fall in the Han range, so a run adjacent to those scripts is not
// leftover Chinese. `exec` continues from the previous match, which keeps the
// scan linear over the multi-thousand-entry baseline check.
const HAN_RUN = /[\u3400-\u4dbf\u4e00-\u9fff]{2,}/gu
const KANA_OR_HANGUL = /[\u3040-\u30ff\uac00-\ud7af]/
const HAN_RUN_MIN = 2
function cjkHanOf(value) {
  HAN_RUN.lastIndex = 0
  let match
  while ((match = HAN_RUN.exec(value)) !== null) {
    const run = match[0]
    if (run.length < HAN_RUN_MIN) continue
    const before =
      value.at(match.index ? match.index - 1 : 0) === undefined
        ? ''
        : String.fromCodePoint(value.codePointAt(match.index - 1) ?? 0)
    const after = value[match.index + run.length] ?? ''
    if (KANA_OR_HANGUL.test(before) || KANA_OR_HANGUL.test(after)) continue
    return run
  }
  return null
}
const HAN_LOCALES = new Set([BASE_LOCALE, 'zh', 'zh-TW'])

// i18next plural categories. A variant key belongs to the locale that owns the
// plural rule, so only the stem takes part in key-set comparison.
const PLURAL_SUFFIX = /_(zero|one|two|few|many|other)$/

const OBFUSCATED_KEYS = [
  {
    runtime: ['footer', 'new' + 'api', 'projectAttributionSuffix'].join('.'),
    serialized: 'footer.new\\u0061pi.projectAttributionSuffix',
  },
]

const BRAND_AND_LITERAL_KEYS = new Set([
  '1M token',
  'AI Proxy',
  'AIGC2D',
  'Alipay',
  'Anthropic',
  'Antigravity',
  'Google Antigravity',
  'API URL',
  'API2GPT',
  'AccessKey / SecretAccessKey',
  'AZURE_OPENAI_ENDPOINT *',
  'Baidu V2',
  'CC Switch',
  'ChatGPT',
  'ChatGPT Subscription (Codex)',
  'Claude',
  'Client ID',
  'Client Secret',
  'Cloudflare',
  'Cohere',
  'credit',
  'DeepSeek',
  'Discord',
  'DoubaoVideo',
  'FastGPT',
  'Gemini',
  'Gemini Image 4K',
  'GitHub',
  'Jimeng',
  'JustSong',
  'LingYiWanWu',
  'LinuxDO',
  'MjProxy',
  'MjProxyPlus',
  'MiniMax',
  'Mistral',
  'MokaAI',
  'Moonshot',
  'New API',
  'New API &lt;noreply@example.com&gt;',
  'NewAPI',
  'OAuth Client Secret',
  'OhMyGPT',
  'Ollama',
  'One API',
  'OpenAI',
  'OpenAIMax',
  'OpenRouter',
  'Pancake',
  'Passkey',
  'Perplexity',
  'QuantumNous',
  'Quota:',
  'Replicate',
  'SiliconFlow',
  'Stripe',
  'Submodel',
  'SunoAPI',
  'Telegram',
  'Tencent',
  'TTFT P50',
  'TTFT P95',
  'TTFT P99',
  'Uptime Kuma',
  'Uptime Kuma URL',
  'Vertex AI',
  'VolcEngine',
  'Waffo Pancake Dashboard',
  'Waffo Pancake MoR',
  'WeChat',
  'WeChat Pay',
  'Webhook URL',
  'Webhook URL:',
  'Well-Known URL',
  'Worker URL',
  'Xinference',
  'Xunfei',
  'Zhipu V4',
  '"default": "us-central1", "claude-3-5-sonnet-20240620": "europe-west1"',
  'edit_this',
  'footer.columns.related.links.midjourney',
  'footer.columns.related.links.newApiKeyTool',
  'my-status',
  'new-api-key-tool',
  'price_xxx',
  'whsec_xxx',
  // Protocol and brand names the api-docs page and channel settings render.
  'Authorization: Bearer <API key>',
  'Anthropic Messages',
  'Command Code',
  'Doubao',
  'Gemini generateContent',
  'Mantle (Messages API)',
  'Moonshot Service',
  'OpenAI Chat Completions',
  'OpenAI Responses',
  'Responses WebSocket',
  'SGLang',
  'System One',
  'Zhipu GLM',
])

function stableStringify(obj) {
  let text = JSON.stringify(obj, null, 2)
  for (const key of OBFUSCATED_KEYS) {
    text = text.replaceAll(`"${key.runtime}":`, `"${key.serialized}":`)
  }
  return `${text}\n`
}

function serializeEntry(key, value) {
  let keyToken = JSON.stringify(key)
  for (const obfuscated of OBFUSCATED_KEYS) {
    keyToken = keyToken.replaceAll(
      `"${obfuscated.runtime}"`,
      `"${obfuscated.serialized}"`
    )
  }
  return `    ${keyToken}: ${JSON.stringify(value)}`
}

function stemOf(key) {
  return key.replace(PLURAL_SUFFIX, '')
}

function pluralCategoriesOf(locale) {
  return new Intl.PluralRules(locale).resolvedOptions().pluralCategories
}

// A plural family is filled with the categories the target locale actually uses,
// so a language with a single form never receives another language's `_few`/`_many`
// variants. The English value of the same category, or of `_other`, is the placeholder.
function missingEntriesFor({ locale, baseKeys, baseTranslation, targetStems }) {
  const categories = pluralCategoriesOf(locale)
  const families = new Map()

  for (const key of baseKeys) {
    const stem = stemOf(key)
    if (targetStems.has(stem)) continue
    if (!families.has(stem)) families.set(stem, [])
    families.get(stem).push(key)
  }

  const entries = []
  for (const [stem, baseFamilyKeys] of families) {
    const ownVariants = baseFamilyKeys.filter((key) => key !== stem)
    if (ownVariants.length === 0) {
      entries.push([stem, baseTranslation[stem]])
      continue
    }
    for (const category of categories) {
      const variantKey = `${stem}_${category}`
      const placeholder =
        baseTranslation[variantKey] ??
        baseTranslation[`${stem}_other`] ??
        baseTranslation[stem]
      entries.push([variantKey, placeholder])
    }
  }
  return entries
}

// Reading the key order from the raw text instead of the parsed object matters:
// JavaScript hoists integer-like keys ("360", "1000") to the front of an object,
// so re-serializing would silently reorder those entries.
function readKeyOrder(raw) {
  return [...raw.matchAll(/^ {4}"((?:[^"\\]|\\.)*)":/gm)].map((match) =>
    JSON.parse(`"${match[1]}"`)
  )
}

function readTranslation(raw, filename) {
  const json = JSON.parse(raw)
  const translation = json?.translation
  if (
    typeof translation !== 'object' ||
    translation === null ||
    Array.isArray(translation)
  ) {
    throw new Error(`${filename} has no "translation" object.`)
  }
  for (const [key, value] of Object.entries(translation)) {
    if (typeof value !== 'string') {
      throw new Error(`${filename} has a non-string value at "${key}".`)
    }
  }
  return translation
}

// Locates the end of the root "translation" object by one linear scan that counts
// braces and brackets outside string literals.
function translationBlock(raw) {
  const openIndex = raw.indexOf('{', raw.indexOf('"translation"'))
  if (openIndex < 0) return { openIndex: -1, closeIndex: -1 }
  let depth = 0
  for (let index = openIndex; index < raw.length; index += 1) {
    const character = raw[index]
    if (character === '"') {
      index += 1
      while (index < raw.length && raw[index] !== '"') {
        index += raw[index] === '\\' ? 2 : 1
      }
      continue
    }
    if (character === '{' || character === '[') depth += 1
    if (character === '}' || character === ']') depth -= 1
    if (depth === 0) return { openIndex, closeIndex: index }
  }
  return { openIndex, closeIndex: -1 }
}

// Appends entries after the last key inside "translation", leaving every other
// line untouched. An empty block gets no leading comma.
function appendEntries(raw, entries) {
  if (entries.length === 0) return raw

  const { openIndex, closeIndex } = translationBlock(raw)
  if (closeIndex < 0) {
    throw new Error('Could not locate the end of the "translation" object.')
  }

  const trimmed = raw.slice(0, closeIndex).trimEnd()
  const emptyBlock = trimmed.lastIndexOf('{') === openIndex
  const needsComma = !emptyBlock && !trimmed.endsWith(',')

  const lines = entries.map(([key, value]) => serializeEntry(key, value))
  return `${trimmed}${needsComma ? ',' : ''}\n${lines.join(',\n')}${raw.slice(closeIndex)}`
}

// Members written outside "translation" are never read by i18next, and a plain
// text move of a member containing braces would miscount them. The root is
// parsed, each surviving member is serialized back with serializeEntry, and the
// whole file is written from that object.
function foldTopLevelMembers(raw) {
  const root = JSON.parse(raw)
  const topLevel = Object.entries(root).filter(([key]) => key !== 'translation')
  if (topLevel.length === 0) return { raw, folded: 0 }

  const translation = root.translation
  for (const [key, value] of topLevel) {
    if (!(key in translation)) translation[key] = value
  }
  return {
    raw: stableStringify({ translation }),
    folded: topLevel.length,
  }
}

function isLikelyUntranslated({ locale, baseValue, value }) {
  if (typeof value !== 'string' || typeof baseValue !== 'string') return false
  if (value !== baseValue) return false

  // Skip short tokens / acronyms / ids
  const s = baseValue.trim()
  if (BRAND_AND_LITERAL_KEYS.has(s)) return false
  if (
    /^https?:\/\//.test(s) ||
    /^\/[\w/-]+/.test(s) ||
    /^[\w.-]+@[\w.-]+$/.test(s) ||
    /^smtp\./i.test(s) ||
    /^socks5:/i.test(s) ||
    s.startsWith('org-') ||
    /^gpt-/i.test(s) ||
    s.startsWith('checkout.') ||
    s.startsWith('footer.') ||
    /^[A-Z0-9_ *./:-]+$/.test(s) ||
    s.startsWith('{') ||
    s.startsWith('[') ||
    s.includes('&#10;')
  ) {
    return false
  }
  if (s.length < 6) return false
  if (!/[A-Za-z]{3,}/.test(s)) return false

  // For locales with non-latin scripts, equality with EN is a strong signal.
  if (locale === 'ja' || locale === 'zh') return true
  if (locale === 'ru') return true

  // For fr/vi: still useful but noisier; keep it conservative.
  if (locale === 'fr' || locale === 'vi') {
    return /\b(the|and|or|to|with|please)\b/i.test(s)
  }

  return false
}

async function loadLocales() {
  const entries = await fs.readdir(LOCALES_DIR, { withFileTypes: true })
  const localeFiles = entries
    .filter((e) => e.isFile() && e.name.endsWith('.json'))
    .map((e) => e.name)
    .sort((a, b) => a.localeCompare(b))

  const baseFilename = `${BASE_LOCALE}.json`
  if (!localeFiles.includes(baseFilename)) {
    throw new Error(`Base locale ${baseFilename} not found.`)
  }

  const rawByLocale = {}
  const translationByLocale = {}
  for (const filename of localeFiles) {
    const locale = filename.replace(/\.json$/i, '')
    const raw = await fs.readFile(path.join(LOCALES_DIR, filename), 'utf8')
    rawByLocale[locale] = raw
    translationByLocale[locale] = readTranslation(raw, filename)
  }
  return { localeFiles, baseFilename, rawByLocale, translationByLocale }
}

// The write path: folds members written outside "translation" back into it, keeps
// only "translation" in every root object, then appends each locale's missing keys
// as English placeholders.
async function syncLocales() {
  const { localeFiles, baseFilename, rawByLocale } = await loadLocales()

  for (const filename of localeFiles) {
    const locale = filename.replace(/\.json$/i, '')
    const { raw: folded } = foldTopLevelMembers(rawByLocale[locale])
    if (folded === rawByLocale[locale]) continue
    await fs.writeFile(path.join(LOCALES_DIR, filename), folded, 'utf8')
    rawByLocale[locale] = folded
  }

  const baseRaw = rawByLocale[BASE_LOCALE]
  const baseTranslation = readTranslation(baseRaw, BASE_LOCALE)
  const baseKeys = readKeyOrder(baseRaw)
  const baseStems = new Set(baseKeys.map(stemOf))

  await fs.mkdir(REPORTS_DIR, { recursive: true })

  const report = {
    base: baseFilename,
    locales: {},
  }

  for (const filename of localeFiles) {
    const locale = filename.replace(/\.json$/i, '')
    const keys = readKeyOrder(rawByLocale[locale])
    const stems = new Set(keys.map(stemOf))

    const extraKeys = keys.filter((key) => !baseStems.has(stemOf(key)))
    const missingEntries =
      locale === BASE_LOCALE
        ? []
        : missingEntriesFor({
            locale,
            baseKeys,
            baseTranslation,
            targetStems: stems,
          })

    // Fill only missing keys, using the English value as a placeholder.
    // Existing values are never rewritten.
    const filled = appendEntries(rawByLocale[locale], missingEntries)

    if (filled !== rawByLocale[locale]) {
      await fs.writeFile(path.join(LOCALES_DIR, filename), filled, 'utf8')
    }

    const filledTranslation = readTranslation(filled, filename)
    const untranslated = {}
    if (locale !== BASE_LOCALE) {
      for (const key of Object.keys(baseTranslation)) {
        if (
          isLikelyUntranslated({
            locale,
            baseValue: baseTranslation[key],
            value: filledTranslation[key],
          })
        ) {
          untranslated[key] = filledTranslation[key]
        }
      }
    }

    report.locales[locale] = {
      file: filename,
      missing: missingEntries.map(([key]) => key),
      extras: extraKeys,
      missingCount: missingEntries.length,
      extrasCount: extraKeys.length,
      untranslatedCount: Object.keys(untranslated).length,
    }

    if (Object.keys(untranslated).length > 0) {
      await fs.writeFile(
        path.join(REPORTS_DIR, `${locale}.untranslated.json`),
        stableStringify(untranslated),
        'utf8'
      )
    } else {
      await fs.rm(path.join(REPORTS_DIR, `${locale}.untranslated.json`), {
        force: true,
      })
    }

    const summary = [
      `${locale}: ${missingEntries.length} missing`,
      `${extraKeys.length} extra`,
      `${Object.keys(untranslated).length} untranslated`,
    ].join(', ')
    console.log(`  ${summary}`)
  }

  await fs.writeFile(
    path.join(REPORTS_DIR, '_sync-report.json'),
    stableStringify(report),
    'utf8'
  )

  console.log(
    `i18n sync done. Report: ${path.join(REPORTS_DIR, '_sync-report.json')}`
  )
}

function lineOf(text, offset) {
  let line = 1
  for (let index = 0; index < offset; index += 1) {
    if (text[index] === '\n') line += 1
  }
  return line
}

// Returns the literal keys passed to t("...") / t('...'), skipping test files,
// locale files and keys assembled at runtime.
function scanSourceKeys(text, relativePath) {
  const found = []
  let searchFrom = 0
  while (searchFrom < text.length) {
    const callIndex = text.indexOf('t(', searchFrom)
    if (callIndex < 0) break
    searchFrom = callIndex + 2
    if (/[\w$]/.test(text[callIndex - 1] ?? '')) continue

    const keyLine = lineOf(text, callIndex)
    let index = callIndex + 2
    while (/\s/.test(text[index] ?? '')) index += 1
    const quote = text[index]
    if (quote !== "'" && quote !== '"') continue

    let key = ''
    let closed = false
    for (index += 1; index < text.length; index += 1) {
      const character = text[index]
      if (character === '\\') {
        key += text[index + 1]
        index += 1
        continue
      }
      if (character === '\n') break
      if (character === quote) {
        closed = true
        break
      }
      key += character
    }
    if (!closed) continue

    let nextIndex = index + 1
    while (/\s/.test(text[nextIndex] ?? '')) nextIndex += 1
    const terminated =
      nextIndex >= text.length || ',)'.includes(text[nextIndex] ?? '')
    if (!terminated || DYNAMIC_KEY_MARKERS.test(key)) continue
    found.push({
      key,
      location: `${relativePath}:${keyLine}`,
    })
  }
  return found
}

async function sourceFiles(dir) {
  const files = []
  for (const entry of await fs.readdir(dir, { withFileTypes: true })) {
    const fullPath = path.join(dir, entry.name)
    if (entry.isDirectory()) {
      if (SKIPPED_SOURCE_DIRS.has(entry.name)) continue
      files.push(...(await sourceFiles(fullPath)))
      continue
    }
    if (
      SOURCE_EXTENSIONS.test(entry.name) &&
      !/\.test\.[jt]sx?$/.test(entry.name)
    ) {
      files.push(fullPath)
    }
  }
  return files
}

function interpolationOf(value) {
  const text = String(value)
  const names = [...text.matchAll(INTERPOLATION)].map((match) => match[1])
  // Some locales keep a placeholder as an opaque marker such as " __ PH_0 __";
  // it still accounts for one variable of the English value.
  const markers = text.match(/__ PH_\d+ __/g)?.length ?? 0
  return new Set([
    ...names,
    ...Array.from({ length: markers }, () => UNNAMED_PLACEHOLDER),
  ])
}

function sameSet(left, right) {
  return (
    left.size === right.size && [...left].every((value) => right.has(value))
  )
}

// The baseline holds thousands of entries per rule, so each side is indexed
// once instead of comparing every defect against every known entry.
function defectIndex(defects) {
  const index = new Map()
  for (const defect of defects) {
    const signature = JSON.stringify(Object.entries(defect).sort())
    index.set(signature, defect)
  }
  return index
}

function withoutRules(defects, baseline) {
  const known = defectIndex(baseline)
  return defects.filter(
    (defect) => !known.has(JSON.stringify(Object.entries(defect).sort()))
  )
}

async function baselineOf() {
  try {
    const baseline = JSON.parse(await fs.readFile(BASELINE_PATH, 'utf8'))
    return { source: [], locales: {}, interpolation: [], cjk: [], ...baseline }
  } catch (error) {
    if (error.code === 'ENOENT') {
      return { source: [], locales: {}, interpolation: [], cjk: [] }
    }
    throw error
  }
}

function describe(defect) {
  if (defect.rule === 'source') {
    return `  source ${defect.location}: "${defect.key}" is missing from ${BASE_LOCALE}.json`
  }
  if (defect.rule === STRUCTURE) {
    const detail = defect.missing ? 'missing' : 'extra'
    return `  ${defect.locale}: ${detail} "${defect.key}" (${defect.stem})`
  }
  if (defect.rule === CJK_RULE) {
    return `  ${defect.locale}: "${defect.key}" contains Chinese text "${defect.han}"`
  }
  const expected = defect.expected.join(', ') || 'none'
  const actual = defect.actual.join(', ') || 'none'
  return `  ${defect.locale}: "${defect.key}" uses {{${actual}}} instead of {{${expected}}}`
}

// Reports what a locale file, the source tree and the baseline disagree on.
async function checkI18n() {
  const { localeFiles, rawByLocale, translationByLocale } = await loadLocales()
  const baseline = await baselineOf()
  const baseTranslation = translationByLocale[BASE_LOCALE]
  const baseSource = new Map()
  for (const file of await sourceFiles(SRC_DIR)) {
    const text = await fs.readFile(file, 'utf8')
    const relativePath = path.relative(SRC_DIR, file).split(path.sep).join('/')
    for (const { key, location } of scanSourceKeys(text, relativePath)) {
      if (key in baseTranslation || baseSource.has(key)) continue
      baseSource.set(key, { rule: 'source', key, location })
    }
  }

  const baseStems = new Set(Object.keys(baseTranslation).map(stemOf))
  const structure = []
  const interpolation = []
  const cjk = []
  for (const filename of localeFiles) {
    const locale = filename.replace(/\.json$/i, '')
    const root = JSON.parse(rawByLocale[locale])
    for (const key of Object.keys(root)) {
      if (key === 'translation') continue
      structure.push({
        rule: STRUCTURE,
        locale,
        key,
        stem: stemOf(key),
        missing: true,
      })
    }
    if (locale === BASE_LOCALE) continue

    const translation = translationByLocale[locale]
    const stems = new Set(Object.keys(translation).map(stemOf))
    for (const stem of baseStems) {
      if (!stems.has(stem)) {
        structure.push({
          rule: STRUCTURE,
          locale,
          key: stem,
          stem,
          missing: true,
        })
      }
    }
    for (const key of Object.keys(translation)) {
      if (!baseStems.has(stemOf(key))) {
        structure.push({
          rule: STRUCTURE,
          locale,
          key,
          stem: stemOf(key),
          missing: false,
        })
      }
    }

    if (!HAN_LOCALES.has(locale)) {
      for (const [key, value] of Object.entries(translation)) {
        const han = cjkHanOf(value)
        if (!han) continue
        cjk.push({ rule: CJK_RULE, locale, key, han })
      }
    }

    for (const [key, baseValue] of Object.entries(baseTranslation)) {
      if (!(key in translation)) continue
      const expected = interpolationOf(baseValue)
      const actual = interpolationOf(translation[key])
      if (!sameSet(expected, actual)) {
        interpolation.push({
          rule: INTERPOLATION_RULE,
          locale,
          key,
          expected: [...expected].sort(),
          actual: [...actual].sort(),
        })
      }
    }
  }

  const current = {
    source: [...baseSource.values()],
    locales: Object.fromEntries(
      localeFiles.map((filename) => {
        const locale = filename.replace(/\.json$/i, '')
        return [locale, structure.filter((defect) => defect.locale === locale)]
      })
    ),
    interpolation,
    cjk,
  }
  const existingLocales = new Set(Object.keys(current.locales))
  const known = {
    source: [],
    locales: Object.fromEntries(
      Object.entries(baseline.locales).filter(([locale]) =>
        existingLocales.has(locale)
      )
    ),
    interpolation: baseline.interpolation,
    cjk: baseline.cjk,
  }
  const violations = [
    ...withoutRules(current.source, known.source),
    ...withoutRules(structure, Object.values(known.locales).flat()),
    ...withoutRules(interpolation, known.interpolation),
    ...withoutRules(cjk, known.cjk),
  ]

  const stale = []
  for (const defect of withoutRules(known.source, current.source)) {
    stale.push(
      `  baseline source "${defect.key}" (${defect.location}) is no longer missing`
    )
  }
  for (const [locale, defects] of Object.entries(known.locales)) {
    for (const defect of withoutRules(defects, current.locales[locale] ?? [])) {
      stale.push(`  baseline ${locale} "${defect.key}" is no longer a defect`)
    }
  }
  for (const [locale, defects] of Object.entries(baseline.locales)) {
    if (existingLocales.has(locale)) continue
    for (const defect of defects) {
      stale.push(`  baseline ${locale} (no such locale file) "${defect.key}"`)
    }
  }
  for (const defect of withoutRules(known.interpolation, interpolation)) {
    stale.push(
      `  baseline ${defect.locale} "${defect.key}" interpolation now matches`
    )
  }
  for (const defect of withoutRules(known.cjk, cjk)) {
    stale.push(
      `  baseline ${defect.locale} "${defect.key}" no longer contains Chinese text`
    )
  }
  for (const defect of violations) console.log(describe(defect))
  console.log(
    `i18n check: ${violations.length} new defects ` +
      `(${violations.filter((defect) => defect.rule === 'source').length} source keys missing from ${BASE_LOCALE}, ` +
      `${violations.filter((defect) => defect.rule === STRUCTURE).length} locale structure, ` +
      `${violations.filter((defect) => defect.rule === INTERPOLATION_RULE).length} interpolation, ` +
      `${violations.filter((defect) => defect.rule === CJK_RULE).length} Chinese text in other locales); ` +
      `baseline ${path.relative(WEB_ROOT, BASELINE_PATH)}`
  )
  if (stale.length > 0) {
    console.log(`i18n check: ${stale.length} stale baseline entries:`)
    for (const line of stale) console.log(line)
  }
  if (violations.length > 0 || stale.length > 0) process.exitCode = 1
}

// `--record-cjk-baseline` rewrites only the cjk list, so the Chinese text the
// locale files already carry is frozen and later edits cannot add more.
async function recordCjkBaseline() {
  const { localeFiles, translationByLocale } = await loadLocales()
  const baseline = await baselineOf()
  const cjk = []
  for (const filename of localeFiles) {
    const locale = filename.replace(/\.json$/i, '')
    if (HAN_LOCALES.has(locale)) continue
    for (const [key, value] of Object.entries(translationByLocale[locale])) {
      const han = cjkHanOf(value)
      if (han) cjk.push({ rule: CJK_RULE, locale, key, han })
    }
  }
  await fs.writeFile(
    BASELINE_PATH,
    `${JSON.stringify({ ...baseline, cjk }, null, 2)}\n`
  )
  console.log(`i18n baseline: recorded ${cjk.length} cjk entries`)
}

async function main() {
  if (process.argv.includes(RECORD_CJK_ARG)) {
    await recordCjkBaseline()
    return
  }
  if (process.argv.includes(CHECK_ARG)) {
    await checkI18n()
    return
  }
  await syncLocales()
}

main().catch((err) => {
  console.error(err)
  process.exitCode = 1
})
