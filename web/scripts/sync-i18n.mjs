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

// This script is executed from the web/ package root (see package.json script).
const LOCALES_DIR = path.resolve('src/i18n/locales')
const BASE_LOCALE = 'en' // the source language, and the only authority on the key set
const REPORTS_DIR = path.join(LOCALES_DIR, '_reports')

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
function missingEntriesFor({
  locale,
  baseKeys,
  baseTranslation,
  targetStems,
}) {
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

// Appends entries after the last existing key, leaving every other line untouched.
function appendEntries(raw, entries) {
  if (entries.length === 0) return raw

  const blockEnd = raw.lastIndexOf('\n  }')
  if (blockEnd < 0) {
    throw new Error('Could not locate the end of the "translation" object.')
  }

  const head = raw.slice(0, blockEnd)
  const trimmed = head.trimEnd()
  const lastLine = trimmed.slice(trimmed.lastIndexOf('\n') + 1)
  const needsComma = !lastLine.endsWith('{') && !lastLine.endsWith(',')

  const lines = entries.map(([key, value]) => serializeEntry(key, value))
  return `${trimmed}${needsComma ? ',' : ''}\n${lines.join(',\n')}${raw.slice(blockEnd)}`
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

async function main() {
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

  const baseTranslation = translationByLocale[BASE_LOCALE]
  const baseKeys = readKeyOrder(rawByLocale[BASE_LOCALE])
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
    const filled =
      locale === BASE_LOCALE
        ? rawByLocale[locale]
        : appendEntries(rawByLocale[locale], missingEntries)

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

main().catch((err) => {
  console.error(err)
  process.exitCode = 1
})
