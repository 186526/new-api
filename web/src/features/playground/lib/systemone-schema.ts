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
/**
 * The request half of the System One contract: the visual question model, its
 * conversion to and from the JSON document the relay accepts, and the checks
 * `relay/systemone_validate.go` applies before forwarding a request.
 */

export const SYSTEM_ONE_QUESTION_TYPES = [
  'noul',
  'choice',
  'score',
  'box',
] as const

export type SystemOneQuestionType = (typeof SYSTEM_ONE_QUESTION_TYPES)[number]

/** Limits the upstream publishes, mirrored from `relay/systemone_validate.go`. */
export const SYSTEM_ONE_LIMITS = {
  choiceOptions: 255,
  scoreLevels: 10,
  nestingDepth: 64,
  requestContextTokens: 64_000,
  perQuestionContextTokens: 32_000,
  longContextTokens: 262_000,
} as const

export const SYSTEM_ONE_IMAGES_HEADER = 'TypeSafe-Danger-Zone-Images'
export const SYSTEM_ONE_LONG_CONTEXT_HEADER =
  'TypeSafe-Danger-Zone-Long-Context'

/** The multipart part that holds the document; no image may use this name. */
export const SYSTEM_ONE_REQUEST_PART = 'request'

export type SystemOneChoiceOption = {
  name: string
  /** Absent when the document wrote the option with no description at all. */
  description?: string
}

/** What the visual builder knows about one question beyond its fields. */
type SystemOneQuestionBase = {
  name: string
  /** Absent when the document omitted `instructions` entirely. */
  instructions?: string
}

export type SystemOneQuestion =
  | (SystemOneQuestionBase & {
      type: 'noul'
      trueCriteria?: string
      falseCriteria?: string
      /** True when the document wrote `criteria`, even as an empty object. */
      hasCriteria?: boolean
    })
  | (SystemOneQuestionBase & {
      type: 'choice'
      options: SystemOneChoiceOption[]
    })
  | (SystemOneQuestionBase & {
      type: 'score'
      levels: string[]
    })
  | (SystemOneQuestionBase & {
      type: 'box'
    })

/** An image the request attaches; `part` is the multipart field name it uses. */
export type SystemOneVisualAsset = {
  name: string
  part: string
  file: File | null
}

/**
 * One value of `state`, held in the shape the document wrote it: a string stays
 * a string even when it spells JSON, an object stays an object. Reading the
 * text back into a field is `stateToText`, which is exact for all three.
 */
export type SystemOneState =
  | { kind: 'string'; text: string }
  | { kind: 'json'; value: SystemOneJsonObject | unknown[] }

export type SystemOneVisualModel = {
  model: string
  state: SystemOneState
  questions: SystemOneQuestion[]
  assets: SystemOneVisualAsset[]
}

export type SystemOneJsonObject = Record<string, unknown>

export type SystemOneProblem = {
  /** Field path the relay uses, without its leading "body". */
  loc: (string | number)[]
  /** The English source text; `problemText` renders it in the interface language. */
  message: string
  type: string
  /** Values the message names, such as the part name it repeats. */
  values?: Record<string, string>
}

export type VisualConversion =
  | { ok: true; model: SystemOneVisualModel }
  | { ok: false; reason: 'unrepresentable'; field: string }

export const SYSTEM_ONE_PRESETS: {
  id: string
  label: string
  model: SystemOneVisualModel
}[] = [
  {
    id: 'choice-score',
    label: 'Choice + Score',
    model: {
      model: '',
      state: {
        kind: 'string',
        text: 'A queue drops messages when the consumer is slower than the producer.',
      },
      questions: [
        {
          name: 'verdict',
          type: 'choice',
          instructions: 'Is the queue lossy?',
          options: [
            { name: 'lossy', description: 'Messages can be lost.' },
            { name: 'reliable', description: 'No message is lost.' },
          ],
        },
        {
          name: 'confidence',
          type: 'score',
          instructions: 'How sure are you about the verdict?',
          levels: ['unsure', 'fairly sure', 'certain'],
        },
      ],
      assets: [],
    },
  },
  {
    id: 'noul',
    label: 'Boolean (noul)',
    model: {
      model: '',
      state: {
        kind: 'string',
        text: 'The user wrote: "Please cancel my subscription immediately and refund this month."',
      },
      questions: [
        {
          name: 'wants_cancellation',
          type: 'noul',
          instructions: 'Is the user asking to cancel their subscription?',
        },
        {
          name: 'wants_refund',
          type: 'noul',
          instructions: 'Is the user requesting a refund?',
        },
      ],
      assets: [],
    },
  },
]

export function isJsonObject(value: unknown): value is SystemOneJsonObject {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

export function parseDocumentJson(
  text: string
): { ok: true; value: SystemOneJsonObject } | { ok: false } {
  let parsed: unknown
  try {
    parsed = JSON.parse(text)
  } catch {
    return { ok: false }
  }
  if (!isJsonObject(parsed)) return { ok: false }
  return { ok: true, value: parsed }
}

/**
 * Reads the state text a user typed into the value the relay receives. Text
 * wrapped in braces or brackets is read as the JSON it spells, and anything
 * else as a string, the only other shape the relay accepts.
 *
 * The conversion happens once, on entry: `documentToVisual` holds the result
 * and `stateToText` writes it back exactly, so switching between the two views
 * never changes the type the upstream sees.
 */
export function stateFromText(text: string): SystemOneState {
  const trimmed = text.trim()
  const bracketed =
    (trimmed.startsWith('{') && trimmed.endsWith('}')) ||
    (trimmed.startsWith('[') && trimmed.endsWith(']'))
  if (bracketed) {
    try {
      const parsed: unknown = JSON.parse(trimmed)
      if (Array.isArray(parsed) || isJsonObject(parsed)) {
        return { kind: 'json', value: parsed }
      }
    } catch {
      // Not JSON after all: the text is the string the user wrote.
    }
  }
  return { kind: 'string', text }
}

/** The text the state is edited as; `stateFromText` reads it back exactly. */
export function stateToText(state: SystemOneState): string {
  return state.kind === 'string'
    ? state.text
    : JSON.stringify(state.value, null, 2)
}

function stateValue(state: SystemOneState): unknown {
  return state.kind === 'string' ? state.text : state.value
}

/** Reads a document's `state` into the shape the builder holds it in. */
function stateFromDocument(value: unknown): SystemOneState | null {
  if (typeof value === 'string') return { kind: 'string', text: value }
  if (Array.isArray(value) || isJsonObject(value)) {
    return { kind: 'json', value }
  }
  return null
}

function textOrNull(value: unknown): string | null {
  if (value === undefined || value === null) return null
  return typeof value === 'string' ? value : null
}

/**
 * Writes one question back to the document. Every field the builder holds is
 * written, including one the user cleared: a visual edit keeps an explicitly
 * empty `instructions` and an empty choice description as `''`, so the
 * document does not silently lose a key on its way through the builder.
 */
function questionToDocument(question: SystemOneQuestion): SystemOneJsonObject {
  const document: SystemOneJsonObject = { type: question.type }
  if (question.instructions !== undefined) {
    document.instructions = question.instructions
  }

  switch (question.type) {
    case 'noul': {
      const criteria: SystemOneJsonObject = {}
      if (question.trueCriteria !== undefined) {
        criteria.true = question.trueCriteria
      }
      if (question.falseCriteria !== undefined) {
        criteria.false = question.falseCriteria
      }
      if (Object.keys(criteria).length > 0 || question.hasCriteria) {
        document.criteria = criteria
      }
      break
    }
    case 'choice':
      document.criteria = Object.fromEntries(
        question.options.map((option) => [
          option.name,
          option.description ?? null,
        ])
      )
      break
    case 'score':
      document.criteria = [...question.levels]
      break
    case 'box':
      break
  }
  return document
}

/** Builds the document the relay receives, from the visual model. */
export function visualToDocument(
  model: SystemOneVisualModel
): SystemOneJsonObject {
  const questions: SystemOneJsonObject = {}
  for (const question of model.questions) {
    questions[question.name] = questionToDocument(question)
  }
  const document: SystemOneJsonObject = {
    model: model.model,
    state: stateValue(model.state),
    questions,
  }
  if (model.assets.length > 0) {
    document.assets = Object.fromEntries(
      model.assets.map((asset) => [asset.name, { part: asset.part }])
    )
  }
  return document
}

const QUESTION_KEYS = new Set(['type', 'instructions', 'criteria'])
const ASSET_KEYS = new Set(['type', 'part', 'format', 'data_base64'])
const DOCUMENT_KEYS = new Set(['model', 'state', 'questions', 'assets'])

/**
 * Projects a request document onto the visual model. A document that the
 * visual editor cannot reproduce exactly is refused rather than edited down,
 * so switching modes never discards a field the user wrote by hand.
 */
export function documentToVisual(
  value: SystemOneJsonObject,
  files: ReadonlyMap<string, File>
): VisualConversion {
  for (const key of Object.keys(value)) {
    if (!DOCUMENT_KEYS.has(key)) {
      return { ok: false, reason: 'unrepresentable', field: key }
    }
  }
  if (typeof value.model !== 'string') {
    return { ok: false, reason: 'unrepresentable', field: 'model' }
  }
  const state = stateFromDocument(value.state)
  if (!state) {
    return { ok: false, reason: 'unrepresentable', field: 'state' }
  }
  if (
    !isJsonObject(value.questions) ||
    Object.keys(value.questions).length === 0
  ) {
    return { ok: false, reason: 'unrepresentable', field: 'questions' }
  }

  const questions: SystemOneQuestion[] = []
  for (const [name, raw] of Object.entries(value.questions)) {
    const question = questionFromDocument(name, raw)
    if (!question) return { ok: false, reason: 'unrepresentable', field: name }
    questions.push(question)
  }

  const assets: SystemOneVisualAsset[] = []
  if (value.assets !== undefined) {
    if (!isJsonObject(value.assets)) {
      return { ok: false, reason: 'unrepresentable', field: 'assets' }
    }
    for (const [name, raw] of Object.entries(value.assets)) {
      if (!isJsonObject(raw)) {
        return { ok: false, reason: 'unrepresentable', field: `assets.${name}` }
      }
      if (Object.keys(raw).some((key) => !ASSET_KEYS.has(key))) {
        return { ok: false, reason: 'unrepresentable', field: `assets.${name}` }
      }
      // The builder holds an asset as a file, so an image written inline as
      // base64 has nowhere to go and would be dropped by the conversion.
      if (raw.data_base64 !== undefined && raw.data_base64 !== null) {
        return {
          ok: false,
          reason: 'unrepresentable',
          field: `assets.${name}.data_base64`,
        }
      }
      if (raw.type !== undefined && raw.type !== 'image') {
        return {
          ok: false,
          reason: 'unrepresentable',
          field: `assets.${name}.type`,
        }
      }
      const part = textOrNull(raw.part)
      if (!part) {
        return {
          ok: false,
          reason: 'unrepresentable',
          field: `assets.${name}.part`,
        }
      }
      assets.push({ name, part, file: files.get(part) ?? null })
    }
  }

  return {
    ok: true,
    model: {
      model: value.model,
      state,
      questions,
      assets,
    },
  }
}

/**
 * Reads one question, keeping the presence of every optional field so the
 * builder can write the document back unchanged: an omitted `instructions`
 * stays omitted, an explicit empty string stays empty, and an absent choice
 * `criteria` (which the relay rejects) is carried until the builder supplies
 * options rather than being invented as an empty option set.
 */
function questionFromDocument(
  name: string,
  raw: unknown
): SystemOneQuestion | null {
  if (!isJsonObject(raw)) return null
  if (Object.keys(raw).some((key) => !QUESTION_KEYS.has(key))) return null
  if (raw.instructions !== undefined && raw.instructions !== null) {
    if (typeof raw.instructions !== 'string') return null
  }
  const instructions =
    typeof raw.instructions === 'string' ? raw.instructions : undefined

  switch (raw.type) {
    case 'noul': {
      if (raw.criteria === undefined || raw.criteria === null) {
        return { name, type: 'noul', instructions }
      }
      if (!isJsonObject(raw.criteria)) return null
      if (
        Object.keys(raw.criteria).some(
          (key) => key !== 'true' && key !== 'false'
        )
      ) {
        return null
      }
      const trueCriteria = textOrNull(raw.criteria.true)
      const falseCriteria = textOrNull(raw.criteria.false)
      if (
        (raw.criteria.true !== undefined &&
          raw.criteria.true !== null &&
          trueCriteria === null) ||
        (raw.criteria.false !== undefined &&
          raw.criteria.false !== null &&
          falseCriteria === null)
      ) {
        return null
      }
      return {
        name,
        type: 'noul',
        instructions,
        hasCriteria: true,
        ...(trueCriteria === null ? {} : { trueCriteria }),
        ...(falseCriteria === null ? {} : { falseCriteria }),
      }
    }
    case 'choice': {
      if (
        raw.criteria !== undefined &&
        raw.criteria !== null &&
        !isJsonObject(raw.criteria)
      ) {
        return null
      }
      const options: SystemOneChoiceOption[] = []
      if (isJsonObject(raw.criteria)) {
        for (const [optionName, description] of Object.entries(raw.criteria)) {
          if (description !== null && typeof description !== 'string') {
            return null
          }
          options.push(
            description === null
              ? { name: optionName }
              : { name: optionName, description }
          )
        }
      }
      return { name, type: 'choice', instructions, options }
    }
    case 'score': {
      if (!Array.isArray(raw.criteria)) return null
      if (raw.criteria.some((level) => typeof level !== 'string')) return null
      return {
        name,
        type: 'score',
        instructions,
        levels: raw.criteria as string[],
      }
    }
    case 'box':
      return { name, type: 'box', instructions }
    default:
      return null
  }
}

/** An empty question of the given type, named as the caller asks. */
export function emptyQuestion(
  type: SystemOneQuestionType,
  name: string
): SystemOneQuestion {
  switch (type) {
    case 'noul':
      return { name, type }
    case 'choice':
      return {
        name,
        type,
        options: [
          { name: 'yes', description: '' },
          { name: 'no', description: '' },
        ],
      }
    case 'score':
      return { name, type, levels: ['low', 'medium', 'high'] }
    case 'box':
      return { name, type }
  }
}

/**
 * Checks the visual model for the things a document cannot express: two
 * questions sharing a name would collapse into one key, and two assets sharing
 * a name or a part would make the body ambiguous.
 *
 * A blank question name carries no second path segment, so its message stays in
 * the global alert: the builder looks a question's messages up by name, and
 * there is no name to look up.
 */
export function visualModelProblems(
  model: SystemOneVisualModel
): SystemOneProblem[] {
  const problems: SystemOneProblem[] = []
  const questionNames = new Set<string>()
  for (const question of model.questions) {
    const name = question.name.trim()
    if (!name) {
      problems.push(
        problem(['questions'], 'Every question needs a name.', 'value_error')
      )
    } else if (questionNames.has(name)) {
      problems.push(
        problem(
          ['questions', name],
          'Two questions share one name.',
          'value_error'
        )
      )
    }
    questionNames.add(name)
  }

  const assetNames = new Set<string>()
  const parts = new Set<string>()
  for (const asset of model.assets) {
    const name = asset.name.trim()
    if (!name) {
      problems.push(
        problem(['assets'], 'Every asset needs a name.', 'value_error')
      )
    } else if (assetNames.has(name)) {
      problems.push(
        problem(['assets', name], 'Two assets share one name.', 'value_error')
      )
    }
    const part = asset.part.trim()
    if (!part) {
      problems.push(
        problem(
          ['assets', name],
          'Every asset needs a part name.',
          'value_error'
        )
      )
    } else if (parts.has(part)) {
      problems.push(
        problem(
          ['assets', name],
          'Two assets share one part name.',
          'value_error'
        )
      )
    }
    assetNames.add(name)
    parts.add(part)
  }
  return problems
}

function nestingDepth(value: unknown): number {
  if (Array.isArray(value)) {
    return 1 + Math.max(0, ...value.map((item) => nestingDepth(item)))
  }
  if (isJsonObject(value)) {
    return (
      1 + Math.max(0, ...Object.values(value).map((item) => nestingDepth(item)))
    )
  }
  return 0
}

function problem(
  loc: (string | number)[],
  message: string,
  type: string,
  values?: Record<string, string>
): SystemOneProblem {
  return { loc, message, type, ...(values ? { values } : {}) }
}

/** The translation function `problemText` renders through. */
export type SystemOneTranslator = (
  key: string,
  values?: Record<string, string>
) => string

/**
 * Renders one problem in the interface language. Messages come from two
 * places — this module's own checks and the relay's 422 `msg` — and both are
 * English source text, so both are looked up as translation keys. A message a
 * locale does not carry yet falls back to the text itself.
 */
export function problemText(
  problem: SystemOneProblem,
  t: SystemOneTranslator
): string {
  return t(problem.message, problem.values)
}

/**
 * Checks a request document as `relay/systemone_validate.go` does, so the
 * builder reports a field before the request is sent. The relay still
 * validates what it receives; this is the same rules read a second time.
 */
export function validateSystemOneDocument(
  document: SystemOneJsonObject,
  options: { longContext: boolean; imagesEnabled: boolean }
): SystemOneProblem[] {
  const problems: SystemOneProblem[] = []

  if (typeof document.model !== 'string' || !document.model.trim()) {
    problems.push(problem(['model'], 'Select a model.', 'missing'))
  }

  const state = document.state
  if (state === undefined || state === null) {
    problems.push(problem(['state'], 'State is required.', 'missing'))
  } else if (
    typeof state !== 'string' &&
    !Array.isArray(state) &&
    !isJsonObject(state)
  ) {
    problems.push(
      problem(
        ['state'],
        'State must be a string, an object or an array.',
        'type_error'
      )
    )
  } else if (nestingDepth(state) > SYSTEM_ONE_LIMITS.nestingDepth) {
    problems.push(
      problem(
        ['state'],
        'Nesting exceeds the maximum of 64 levels.',
        'too_deep'
      )
    )
  }

  const questionNames: string[] = []
  if (document.questions === undefined || document.questions === null) {
    problems.push(
      problem(['questions'], 'At least one question is required.', 'missing')
    )
  } else if (!isJsonObject(document.questions)) {
    problems.push(
      problem(['questions'], 'Questions must be an object.', 'dict_type')
    )
  } else if (Object.keys(document.questions).length === 0) {
    problems.push(
      problem(['questions'], 'At least one question is required.', 'too_short')
    )
  } else {
    for (const [name, raw] of Object.entries(document.questions)) {
      questionNames.push(name)
      problems.push(...validateQuestion(name, raw))
    }
  }

  let assetCount = 0
  if (document.assets !== undefined && document.assets !== null) {
    if (!isJsonObject(document.assets)) {
      problems.push(
        problem(['assets'], 'Assets must be an object.', 'dict_type')
      )
    } else {
      assetCount = Object.keys(document.assets).length
      for (const [name, raw] of Object.entries(document.assets)) {
        problems.push(...validateAsset(name, raw))
      }
    }
  }

  if (!options.imagesEnabled) {
    if (assetCount > 0) {
      problems.push(
        problem(
          ['assets'],
          '{{header}} must be true to send assets.',
          'header_missing',
          { header: SYSTEM_ONE_IMAGES_HEADER }
        )
      )
    }
    if (hasBoxQuestion(document.questions)) {
      problems.push(
        problem(
          ['questions'],
          '{{header}} must be true to ask a box question.',
          'header_missing',
          { header: SYSTEM_ONE_IMAGES_HEADER }
        )
      )
    }
  }

  if (problems.length > 0) return problems
  return validateContextBudget(document, questionNames, options.longContext)
}

function hasBoxQuestion(questions: unknown): boolean {
  if (!isJsonObject(questions)) return false
  return Object.values(questions).some(
    (question) => isJsonObject(question) && question.type === 'box'
  )
}

function validateQuestion(name: string, raw: unknown): SystemOneProblem[] {
  if (!isJsonObject(raw)) {
    return [
      problem(
        ['questions', name],
        'A question must be an object.',
        'dict_type'
      ),
    ]
  }
  const base = ['questions', name]
  if (raw.type === undefined || raw.type === null) {
    return [problem([...base, 'type'], 'Field required', 'missing')]
  }
  if (typeof raw.type !== 'string') {
    return [problem([...base, 'type'], 'Type must be a string.', 'string_type')]
  }
  if (!(SYSTEM_ONE_QUESTION_TYPES as readonly string[]).includes(raw.type)) {
    return [
      problem(
        [...base, 'type'],
        "Type must be 'noul', 'choice', 'score' or 'box'.",
        'literal_error'
      ),
    ]
  }

  const problems: SystemOneProblem[] = []
  const criteria = raw.criteria
  const hasUsableInstructions =
    raw.instructions !== undefined &&
    raw.instructions !== null &&
    (typeof raw.instructions !== 'string' || raw.instructions.trim() !== '')

  switch (raw.type) {
    case 'choice': {
      if (criteria === undefined || criteria === null) {
        problems.push(
          problem([...base, 'criteria'], 'Field required', 'missing')
        )
        break
      }
      if (!isJsonObject(criteria)) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'Choices must be an object.',
            'dict_type'
          )
        )
        break
      }
      const count = Object.keys(criteria).length
      if (count === 0) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'At least one choice is required.',
            'too_short'
          )
        )
      }
      if (count > SYSTEM_ONE_LIMITS.choiceOptions) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'At most 255 choices are allowed.',
            'too_long'
          )
        )
      }
      break
    }
    case 'score': {
      if (criteria === undefined || criteria === null) {
        problems.push(
          problem([...base, 'criteria'], 'Field required', 'missing')
        )
        break
      }
      if (!Array.isArray(criteria)) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'Levels must be an array.',
            'list_type'
          )
        )
        break
      }
      if (criteria.length === 0) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'At least one level is required.',
            'too_short'
          )
        )
      }
      if (criteria.length > SYSTEM_ONE_LIMITS.scoreLevels) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'At most 10 levels are allowed.',
            'too_long'
          )
        )
      }
      break
    }
    case 'noul': {
      if (
        criteria !== undefined &&
        criteria !== null &&
        !isJsonObject(criteria)
      ) {
        problems.push(
          problem(
            [...base, 'criteria'],
            'Criteria must be an object.',
            'dict_type'
          )
        )
      }
      if (
        (criteria === undefined || criteria === null) &&
        !hasUsableInstructions
      ) {
        problems.push(
          problem(
            base,
            'A noul question needs instructions or criteria.',
            'value_error'
          )
        )
      }
      break
    }
    case 'box': {
      if (!hasUsableInstructions) {
        problems.push(
          problem([...base, 'instructions'], 'Field required', 'missing')
        )
      }
      break
    }
  }

  if (nestingDepth(raw.instructions) > SYSTEM_ONE_LIMITS.nestingDepth) {
    problems.push(
      problem(
        [...base, 'instructions'],
        'Nesting exceeds the maximum of 64 levels.',
        'too_deep'
      )
    )
  }
  if (nestingDepth(criteria) > SYSTEM_ONE_LIMITS.nestingDepth) {
    problems.push(
      problem(
        [...base, 'criteria'],
        'Nesting exceeds the maximum of 64 levels.',
        'too_deep'
      )
    )
  }
  return problems
}

function validateAsset(name: string, raw: unknown): SystemOneProblem[] {
  if (!isJsonObject(raw)) {
    return [
      problem(['assets', name], 'An asset must be an object.', 'dict_type'),
    ]
  }
  const base = ['assets', name]
  const problems: SystemOneProblem[] = []
  if (raw.type !== undefined && raw.type !== null && raw.type !== 'image') {
    problems.push(
      problem([...base, 'type'], "Type must be 'image'.", 'literal_error')
    )
  }
  const hasData = raw.data_base64 !== undefined && raw.data_base64 !== null
  const hasPart = raw.part !== undefined && raw.part !== null && raw.part !== ''
  if (
    hasPart &&
    typeof raw.part === 'string' &&
    raw.part.trim() === SYSTEM_ONE_REQUEST_PART
  ) {
    // Whichever editor wrote the document, the multipart body would carry two
    // `request` parts, and the relay reads the first as the document.
    problems.push(
      problem(
        [...base, 'part'],
        '"{{part}}" is reserved for the document. Use another part name.',
        'value_error',
        { part: SYSTEM_ONE_REQUEST_PART }
      )
    )
  }
  if (hasData) {
    if (raw.format === undefined || raw.format === null) {
      problems.push(problem([...base, 'format'], 'Field required', 'missing'))
    } else if (
      typeof raw.format !== 'string' ||
      !['png', 'jpg', 'jpeg'].includes(raw.format)
    ) {
      problems.push(
        problem(
          [...base, 'format'],
          "Format must be 'png', 'jpg' or 'jpeg'.",
          'literal_error'
        )
      )
    }
  } else if (!hasPart) {
    problems.push(
      problem(base, 'An asset needs data_base64 or part.', 'value_error')
    )
  }
  return problems
}

/** The unknown-weight estimator `tokenkit.EstimateFamily` uses. */
const ESTIMATOR_WEIGHTS = {
  word: 1.02,
  number: 1.55,
  cjk: 0.85,
  symbol: 0.4,
  math: 2.68,
  url: 1.0,
  at: 2.0,
  emoji: 2.12,
  newline: 0.5,
  space: 0.42,
} as const

function isCjk(code: number): boolean {
  return (
    (code >= 0x3040 && code <= 0x30ff) ||
    (code >= 0xac00 && code <= 0xd7a3) ||
    (code >= 0x4e00 && code <= 0x9fff) ||
    (code >= 0x3400 && code <= 0x4dbf)
  )
}

function isEmoji(code: number): boolean {
  return (
    (code >= 0x1f300 && code <= 0x1f9ff) ||
    (code >= 0x2600 && code <= 0x26ff) ||
    (code >= 0x2700 && code <= 0x27bf) ||
    (code >= 0x1fa00 && code <= 0x1faff)
  )
}

function isMathSymbol(code: number): boolean {
  return (
    (code >= 0x2200 && code <= 0x22ff) ||
    (code >= 0x2a00 && code <= 0x2aff) ||
    (code >= 0x1d400 && code <= 0x1d7ff)
  )
}

function isUrlDelimiter(character: string): boolean {
  return '/:?&=;#%'.includes(character)
}

function estimateTokens(text: string): number {
  const w = ESTIMATOR_WEIGHTS
  let count = 0
  let run: 'latin' | 'number' | null = null
  for (const character of text) {
    const code = character.codePointAt(0) ?? 0
    if (/\s/u.test(character)) {
      run = null
      count += character === '\n' || character === '\t' ? w.newline : w.space
      continue
    }
    if (isCjk(code)) {
      run = null
      count += w.cjk
      continue
    }
    if (isEmoji(code)) {
      run = null
      count += w.emoji
      continue
    }
    if (/[\p{L}\p{N}]/u.test(character)) {
      const next = /\p{N}/u.test(character) ? 'number' : 'latin'
      if (run !== next) {
        count += next === 'number' ? w.number : w.word
        run = next
      }
      continue
    }
    run = null
    if (isMathSymbol(code)) count += w.math
    else if (character === '@') count += w.at
    else if (isUrlDelimiter(character)) count += w.url
    else count += w.symbol
  }
  return Math.ceil(count)
}

function validateContextBudget(
  document: SystemOneJsonObject,
  questionNames: string[],
  longContext: boolean
): SystemOneProblem[] {
  const perRequest = longContext
    ? SYSTEM_ONE_LIMITS.longContextTokens
    : SYSTEM_ONE_LIMITS.requestContextTokens
  const perQuestion = longContext
    ? SYSTEM_ONE_LIMITS.longContextTokens
    : SYSTEM_ONE_LIMITS.perQuestionContextTokens

  const stateTokens = estimateTokens(JSON.stringify(document.state ?? null))
  const questions = isJsonObject(document.questions) ? document.questions : {}
  let total = stateTokens
  let widest = 0
  for (const name of questionNames) {
    const tokens = estimateTokens(JSON.stringify(questions[name] ?? null))
    total += tokens
    if (tokens > widest) widest = tokens
  }

  if (total > perRequest) {
    return [
      problem(
        [],
        "The request is longer than the model's context length, so it was not sent.",
        'max_tokens_exceeded'
      ),
    ]
  }
  if (stateTokens + widest > perQuestion) {
    return [
      problem(
        ['questions'],
        'State plus one question is longer than the per-question context length.',
        'max_tokens_exceeded'
      ),
    ]
  }
  return []
}

/** Groups problems by the question or asset name each one names. */
export function problemsByName(
  problems: SystemOneProblem[],
  head: 'questions' | 'assets'
): Map<string, SystemOneProblem[]> {
  const grouped = new Map<string, SystemOneProblem[]>()
  for (const item of problems) {
    const [field, name] = item.loc
    if (field !== head || typeof name !== 'string') continue
    const messages = grouped.get(name.trim()) ?? []
    messages.push(item)
    grouped.set(name.trim(), messages)
  }
  return grouped
}

/** The image parts a document asks for, each mapped to the asset naming it. */
function referencedAssetParts(
  document: SystemOneJsonObject
): Map<string, string> {
  const referenced = new Map<string, string>()
  if (!isJsonObject(document.assets)) return referenced
  for (const [name, raw] of Object.entries(document.assets)) {
    if (!isJsonObject(raw)) continue
    const part = textOrNull(raw.part)
    if (part) referenced.set(part, name)
  }
  return referenced
}

/**
 * The files a multipart body carries beside its document, in document order.
 * A part the document does not name is left out, since the relay rejects a
 * part nothing refers to.
 */
export function documentParts(
  document: SystemOneJsonObject,
  assets: SystemOneVisualAsset[]
): { part: string; file: File }[] {
  const held = new Map(
    assets.flatMap((asset) =>
      asset.file ? [[asset.part, asset.file] as const] : []
    )
  )
  return [...referencedAssetParts(document).keys()].flatMap((part) => {
    const file = held.get(part)
    return file ? [{ part, file }] : []
  })
}

/**
 * Checks a document as `relay/systemone_validate.go` and
 * `relaykit/systemone/multipart.go` do, so the builder reports a field before
 * the request is sent. The relay still validates what it receives; this is the
 * same rules read a second time.
 *
 * `visual` supplies the attached files: an asset naming a part no file carries
 * cannot be sent, because the multipart body would lack the image it refers to.
 */
export function systemOneProblems(
  document: SystemOneJsonObject,
  visual: SystemOneVisualAsset[],
  options: { longContext: boolean; imagesEnabled: boolean }
): SystemOneProblem[] {
  const held = new Set(
    visual.flatMap((asset) => (asset.file ? [asset.part] : []))
  )
  const missingFiles = [...referencedAssetParts(document)]
    .filter(([part]) => !held.has(part))
    .map(([, name]) =>
      problem(['assets', name], 'Attach an image for this asset.', 'missing')
    )
  return [...missingFiles, ...validateSystemOneDocument(document, options)]
}

/**
 * One answer of a decision response. Every shape carries a confidence except
 * `noul`, which is the probability itself and may report none.
 */
export type SystemOneAnswer =
  | { type: 'noul'; value: number; confidence: number | null }
  | {
      type: 'choice'
      choice: string
      confidence: number | null
      probabilities: { name: string; value: number }[]
    }
  | {
      type: 'score'
      score: number
      confidence: number | null
      legend: { level: string; label: string }[]
      probabilities: { name: string; value: number }[]
    }
  | {
      type: 'box'
      box: { top: number; bottom: number; left: number; right: number }
      confidence: number | null
    }

export type SystemOneAnswerEntry = {
  name: string
  answer: SystemOneAnswer
  /** The instruction the submitted question carried, as text. */
  instructions?: string
  /** The number of score levels the submitted question's criteria named. */
  levelCount?: number
  /** The option names the submitted Choice question's criteria named. */
  choiceOptions?: readonly string[]
}

export type SystemOneAnswered = {
  model: string
  answers: SystemOneAnswerEntry[]
  inputTokens: number
  outputTokens: number
}

/** A finite number the response reported, or null when it reported none. */
function reportedNumber(value: unknown): number | null {
  if (typeof value !== 'number' || !Number.isFinite(value)) return null
  return value
}

/**
 * A reported fraction: a probability or a confidence, which the contract
 * defines on 0..1. A value written outside that range is held to it, so the
 * card neither prints a negative share nor a complement above 100 percent.
 * A score is a level index rather than a fraction, and a box edge is already
 * held to the image by `box-overlay`, so neither is read through this.
 */
function reportedFraction(value: unknown): number | null {
  const number = reportedNumber(value)
  if (number === null) return null
  return Math.min(1, Math.max(0, number))
}

type ProbabilityEntry = { name: string; value: number }

function probabilityEntries(probabilities: unknown): ProbabilityEntry[] {
  if (!isJsonObject(probabilities)) return []
  const entries: ProbabilityEntry[] = []
  for (const [name, raw] of Object.entries(probabilities)) {
    const value = reportedFraction(raw)
    if (value !== null) entries.push({ name, value })
  }
  return entries
}

/**
 * The level number a probability or legend key names, or null when the key is
 * not written as an integer. `Number('')` and `Number(' ')` are 0, so reading
 * a key through `Number` alone would let an empty key stand in for level 0 and
 * push the real `"0"` entry out of its place. A key longer than the safe
 * integer range reads as `Infinity` or collides with its neighbour once
 * converted, so it names no level either.
 */
export function levelFromName(name: string): number | null {
  const trimmed = name.trim()
  if (!/^-?\d+$/.test(trimmed)) return null
  const level = Number(trimmed)
  return Number.isSafeInteger(level) ? level : null
}

/** The sort weight of a level key: its number, or after every numbered key. */
function levelOrder(name: string): number {
  return levelFromName(name) ?? Number.MAX_SAFE_INTEGER
}

/** A legend value as the text a card can show: strings stay as written. */
function legendLabel(value: unknown): string | null {
  if (typeof value === 'string') return value
  if (value === undefined || value === null) return null
  if (isLosslessLabel(value)) {
    const what = textOrNull(value.what) ?? ''
    return value.examples && value.examples.length > 0
      ? `${what}: ${value.examples.join(', ')}`
      : what
  }
  return JSON.stringify(value)
}

type LosslessLabel = { what: string; examples?: string[] }

/** Whether a legend object is exactly `{what, examples}` and loses nothing. */
function isLosslessLabel(value: unknown): value is LosslessLabel {
  if (!isJsonObject(value)) return false
  const keys = Object.keys(value)
  if (keys.some((key) => key !== 'what' && key !== 'examples')) return false
  if (typeof value.what !== 'string') return false
  if (value.examples === undefined) return true
  return (
    Array.isArray(value.examples) &&
    value.examples.every((example) => typeof example === 'string')
  )
}

/**
 * The instruction a submitted question carried, as one line of text. A string
 * is kept as written; a structure is written back as JSON so no field is lost.
 */
function instructionText(value: unknown): string | undefined {
  if (typeof value === 'string') return value.trim() ? value : undefined
  if (value === undefined || value === null) return undefined
  if (isJsonObject(value) || Array.isArray(value)) return JSON.stringify(value)
  return String(value)
}

type SubmittedQuestion = {
  instructions?: string
  levelCount?: number
  choiceOptions?: readonly string[]
}

/** Reads what the submitted document says about one question, by name. */
function submittedQuestions(
  document: SystemOneJsonObject | undefined
): Map<string, SubmittedQuestion> | null {
  if (!document || !isJsonObject(document.questions)) return null
  const questions = new Map<string, SubmittedQuestion>()
  for (const [name, raw] of Object.entries(document.questions)) {
    if (!isJsonObject(raw)) {
      questions.set(name, {})
      continue
    }
    const question: SubmittedQuestion = {}
    const instructions = instructionText(raw.instructions)
    if (instructions !== undefined) question.instructions = instructions
    if (Array.isArray(raw.criteria)) question.levelCount = raw.criteria.length
    // A Choice response may score only some of the options; the names the
    // question was submitted with are what the card fills the gaps from.
    if (raw.type === 'choice' && isJsonObject(raw.criteria)) {
      question.choiceOptions = Object.keys(raw.criteria)
    }
    questions.set(name, question)
  }
  return questions
}

function parseAnswer(raw: unknown): SystemOneAnswer | null {
  if (!isJsonObject(raw)) return null
  const confidence = reportedFraction(raw.confidence)

  switch (raw.type) {
    case 'noul': {
      const value = reportedFraction(raw.noul ?? raw.probability ?? raw.value)
      if (value === null) return null
      return { type: 'noul', value, confidence }
    }
    case 'choice': {
      if (typeof raw.choice !== 'string') return null
      const probabilities = probabilityEntries(raw.probabilities).sort(
        (left, right) => right.value - left.value
      )
      return {
        type: 'choice',
        choice: raw.choice,
        confidence,
        probabilities,
      }
    }
    case 'score': {
      const score = reportedNumber(raw.score)
      if (score === null) return null
      const legend: { level: string; label: string }[] = []
      if (isJsonObject(raw.legend)) {
        for (const [level, value] of Object.entries(raw.legend)) {
          const label = legendLabel(value)
          if (label !== null) legend.push({ level, label })
        }
      }
      const probabilities = probabilityEntries(raw.probabilities).sort(
        (left, right) => levelOrder(left.name) - levelOrder(right.name)
      )
      return {
        type: 'score',
        score,
        confidence,
        legend,
        probabilities,
      }
    }
    case 'box': {
      const box = isJsonObject(raw.box) ? raw.box : raw
      const top = reportedNumber(box.top)
      const bottom = reportedNumber(box.bottom)
      const left = reportedNumber(box.left)
      const right = reportedNumber(box.right)
      if (top === null || bottom === null || left === null || right === null) {
        return null
      }
      return { type: 'box', box: { top, bottom, left, right }, confidence }
    }
    default:
      return null
  }
}

/**
 * Reads a successful decision response: `{model, answers, usage}`. An answer
 * whose shape this build does not know is skipped rather than shown wrong.
 *
 * `document` is the request document as it was submitted. When it is passed,
 * the answers are listed in the order its questions were written, and each
 * carries the instruction, score range and choice option names that were sent —
 * so an answer is still read against its own question after the draft has been
 * edited. An answer the submitted document does not name is appended, not
 * dropped.
 */
export function parseAnswered(
  body: unknown,
  document?: SystemOneJsonObject
): SystemOneAnswered | null {
  if (!isJsonObject(body) || !isJsonObject(body.answers)) return null
  const submitted = submittedQuestions(document)
  const names = new Set(Object.keys(body.answers))
  const answered = new Set<string>()
  const ordered: string[] = []
  for (const name of submitted?.keys() ?? []) {
    if (names.has(name)) {
      ordered.push(name)
      answered.add(name)
    }
  }
  for (const name of names) {
    if (!answered.has(name)) ordered.push(name)
  }

  const answers: SystemOneAnswerEntry[] = []
  for (const name of ordered) {
    const answer = parseAnswer(body.answers[name])
    if (!answer) continue
    const entry: SystemOneAnswerEntry = { name, answer }
    const question = submitted?.get(name)
    if (question?.instructions !== undefined) {
      entry.instructions = question.instructions
    }
    if (answer.type === 'score' && question?.levelCount !== undefined) {
      entry.levelCount = question.levelCount
    }
    if (answer.type === 'choice' && question?.choiceOptions) {
      entry.choiceOptions = question.choiceOptions
    }
    answers.push(entry)
  }

  const usage = isJsonObject(body.usage) ? body.usage : {}
  return {
    model: typeof body.model === 'string' ? body.model : '',
    answers,
    inputTokens:
      typeof usage.input_tokens === 'number' ? usage.input_tokens : 0,
    outputTokens:
      typeof usage.output_tokens === 'number' ? usage.output_tokens : 0,
  }
}

/**
 * The image part each box question asks about, keyed by question name.
 *
 * A box question names the image to search with a backticked token, a path into
 * `state` (`photo`, `frames[2].frame`, `faces.happy`); the string the path
 * reaches names an asset, as the whole value or inside a longer string. An
 * asset name written in the instruction without a token is the picture to
 * compare against, not the canvas, so it is never chosen here: a request that
 * sent several images and names no path draws nothing rather than guessing.
 *
 * A token that reaches an inline `data_base64` asset names no local picture, so
 * the question draws nothing either; when several tokens name different images,
 * the question names no single canvas. When the request attached exactly one
 * image and the question names no path, that image is the canvas.
 */
export function resolveQuestionImageParts(
  document: SystemOneJsonObject
): Map<string, string> {
  const resolved = new Map<string, string>()
  if (!isJsonObject(document.questions)) return resolved

  const assets = isJsonObject(document.assets) ? document.assets : {}
  const assetNames = Object.keys(assets)
  const assetParts = new Map<string, string>()
  for (const name of assetNames) {
    const raw = assets[name]
    if (!isJsonObject(raw)) continue
    const part = textOrNull(raw.part)
    if (part) assetParts.set(name, part)
  }
  const state = document.state
  const onlyPart = submittedImagePart(document)

  for (const [name, raw] of Object.entries(document.questions)) {
    if (!isJsonObject(raw) || raw.type !== 'box') continue
    const tokens = instructionStrings(raw.instructions).flatMap(
      backtickedTokens
    )
    const namedByToken = new Set<string>()
    let namesInlineImage = false
    let namesSeveralImages = false
    for (const token of tokens) {
      const value = stateValueAt(state, token)
      if (typeof value !== 'string') continue
      const referenced = assetsInString(value, assetNames)
      if (referenced.length > 1) {
        namesSeveralImages = true
        continue
      }
      if (referenced.length === 0) continue
      const [asset] = referenced
      if (assetParts.has(asset)) namedByToken.add(asset)
      else namesInlineImage = true
    }

    if (namedByToken.size === 1 && !namesInlineImage && !namesSeveralImages) {
      resolved.set(name, assetParts.get([...namedByToken][0]) as string)
      continue
    }
    if (namedByToken.size === 0 && !namesInlineImage && onlyPart) {
      resolved.set(name, onlyPart)
    }
  }
  return resolved
}

/**
 * The image part a request carried when it carried exactly one image. A
 * request that sent several images, or an inline image beside a local one,
 * names no single picture a box answer could be drawn on.
 */
export function submittedImagePart(
  document: SystemOneJsonObject
): string | undefined {
  if (!isJsonObject(document.assets)) return undefined
  const assets = Object.values(document.assets)
  if (assets.length !== 1) return undefined
  const [asset] = assets
  if (!isJsonObject(asset)) return undefined
  return textOrNull(asset.part) ?? undefined
}

/** Every string an instruction is written with, at any depth. */
function instructionStrings(value: unknown): string[] {
  if (typeof value === 'string') return [value]
  if (Array.isArray(value)) return value.flatMap(instructionStrings)
  if (isJsonObject(value)) {
    return Object.values(value).flatMap(instructionStrings)
  }
  return []
}

/** The segments of a state path: `frames[2].frame` reads as three steps. */
function pathSegments(path: string): (string | number)[] {
  const segments: (string | number)[] = []
  for (const match of path.matchAll(/\[\s*(\d+)\s*\]|([^.[\]]+)/g)) {
    if (match[1] !== undefined) {
      segments.push(Number(match[1]))
      continue
    }
    const name = match[2].trim()
    if (!name) return []
    segments.push(name)
  }
  return segments
}

/** The value a state path reaches, or undefined when the path does not. */
function stateValueAt(state: unknown, path: string): unknown {
  const segments = pathSegments(path)
  if (segments.length === 0) return undefined
  let current = state
  for (const segment of segments) {
    if (typeof segment === 'number') {
      if (!Array.isArray(current) || segment >= current.length) return undefined
      current = current[segment]
      continue
    }
    if (!isJsonObject(current)) return undefined
    current = current[segment]
  }
  return current
}

// A character that can continue an identifier: any letter or digit in any
// script, plus the two separators an asset name may carry. A surrogate pair is
// read whole, so an astral letter still counts as a letter.
const NAME_CHARACTER = /^[\p{L}\p{N}_-]$/u

/** The code point ending just before `at`, or undefined at the string start. */
function codePointBefore(value: string, at: number): string | undefined {
  if (at <= 0) return undefined
  const low = value.charCodeAt(at - 1)
  if (low >= 0xdc00 && low <= 0xdfff && at >= 2) {
    const high = value.charCodeAt(at - 2)
    if (high >= 0xd800 && high <= 0xdbff) return value.slice(at - 2, at)
  }
  return value.charAt(at - 1)
}

/** The code point starting at `at`, or undefined at the string end. */
function codePointAt(value: string, at: number): string | undefined {
  const code = value.codePointAt(at)
  return code === undefined ? undefined : String.fromCodePoint(code)
}

/**
 * Whether `name` sits in `value` at `at` as a whole name rather than as a
 * fragment of a longer one. `room` is named in `the room, not the bedroom`,
 * but not in `bedroom`: the character before it is a letter and the character
 * after it continues the word. The ends of the string count as boundaries, so
 * a name at the very start or end of the value still matches.
 *
 * A letter is any letter, not just a Latin one: `猫` does not sit inside
 * `熊猫`, and `é` does not sit inside `café`.
 *
 * Each side is read as one adjacent code point rather than as a slice of the
 * value: `assetsInString` calls this once per occurrence, and the state a
 * question points at has no length cap, so this check must stay O(1).
 */
function nameAt(value: string, at: number, name: string): boolean {
  const before = codePointBefore(value, at)
  if (before !== undefined && NAME_CHARACTER.test(before)) return false
  const after = codePointAt(value, at + name.length)
  return after === undefined || !NAME_CHARACTER.test(after)
}

/** The assets a string references: the whole value, or names written in it. */
function assetsInString(value: string, names: string[]): string[] {
  const trimmed = value.trim()
  if (names.includes(trimmed)) return [trimmed]
  const hits: { at: number; name: string }[] = []
  for (const name of names) {
    if (!name) continue
    let at = value.indexOf(name)
    while (at !== -1) {
      if (nameAt(value, at, name)) hits.push({ at, name })
      // Step one character, not one name: a name can begin inside the span an
      // earlier rejected attempt covered, as `a.a` does in `xa.a.a`.
      at = value.indexOf(name, at + 1)
    }
  }
  hits.sort(
    (left, right) => left.at - right.at || right.name.length - left.name.length
  )
  const referenced: string[] = []
  let end = 0
  for (const hit of hits) {
    if (hit.at < end) continue
    if (!referenced.includes(hit.name)) referenced.push(hit.name)
    end = hit.at + hit.name.length
  }
  return referenced
}

/** The names written between backticks in an instruction, in order. */
function backtickedTokens(instructions: string): string[] {
  return [...instructions.matchAll(/`([^`]+)`/g)].map((match) => match[1])
}
