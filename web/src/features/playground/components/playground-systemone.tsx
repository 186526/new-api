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
import { useQuery } from '@tanstack/react-query'
import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Field, FieldDescription, FieldLabel } from '@/components/ui/field'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'

import { buildCurlCommand } from '../lib/curl-builder'
import {
  SYSTEM_ONE_PUBLIC_DECISION_PATH,
  listSystemOneModels,
  parseProblems,
  runSystemOneRequest,
} from '../lib/systemone-request'
import {
  SYSTEM_ONE_PRESETS,
  documentParts,
  documentToVisual,
  parseAnswered,
  parseDocumentJson,
  problemText,
  problemsByName,
  resolveQuestionImageParts,
  stateFromText,
  stateToText,
  submittedImagePart,
  systemOneProblems,
  visualModelProblems,
  visualToDocument,
  type SystemOneJsonObject,
  type SystemOneProblem,
  type SystemOneVisualModel,
} from '../lib/systemone-schema'
import { PlaygroundGroupSelect } from './shared/playground-group-select'
import { ResponseViewer } from './shared/response-viewer'
import { WorkbenchLayout } from './shared/workbench-layout'
import { DecisionResult } from './systemone/decision-result'
import { DocumentEditor, type DocumentMode } from './systemone/document-editor'

function formatDocument(model: SystemOneVisualModel): string {
  return JSON.stringify(visualToDocument(model), null, 2)
}

function filesByPart(model: SystemOneVisualModel): Map<string, File> {
  return new Map(
    model.assets.flatMap((asset) =>
      asset.file ? [[asset.part, asset.file] as const] : []
    )
  )
}

/** The request a response answers: its document and the images it carried. */
type SystemOneSubmission = {
  document: SystemOneJsonObject
  parts: { part: string; file: File }[]
}

type SystemOneRun = {
  status: number
  ok: boolean
  body: unknown
  rawText: string
  durationMs: number
  submission: SystemOneSubmission
}

const NO_PARTS: { part: string; file: File }[] = []

const NO_URLS: Map<string, string> = new Map()

type PartUrlBatch = {
  parts: { part: string; file: File }[]
  urls: Map<string, string>
}

/** A URL per submitted image part, created and revoked in one effect. */
function usePartUrls(
  parts: { part: string; file: File }[]
): Map<string, string> {
  const [batch, setBatch] = useState<PartUrlBatch>(() => ({
    parts: NO_PARTS,
    urls: NO_URLS,
  }))
  useEffect(() => {
    const urls = new Map<string, string>()
    try {
      for (const entry of parts) {
        urls.set(entry.part, URL.createObjectURL(entry.file))
      }
    } catch {
      for (const url of urls.values()) URL.revokeObjectURL(url)
      setBatch({ parts, urls: NO_URLS })
      return
    }
    setBatch({ parts, urls })
    return () => {
      for (const url of urls.values()) URL.revokeObjectURL(url)
    }
  }, [parts])
  // A batch is only ever read against the parts it was made for, so a new
  // submission never draws on the previous submission's URLs.
  return batch.parts === parts ? batch.urls : NO_URLS
}

/**
 * The System One workbench. The visual builder and the JSON tab edit the same
 * request document: while the visual view is open the document is derived from
 * the builder, and a hand-written document is what the JSON view sends, so an
 * edit is never silently replaced by the builder's own rendering.
 */
export function PlaygroundSystemOne(props: { userId: number; group?: string }) {
  const { t } = useTranslation()
  const id = useId()
  const pending = useRef<AbortController | null>(null)

  const [group, setGroup] = useState(props.group ?? '')
  const [visual, setVisual] = useState<SystemOneVisualModel>(
    SYSTEM_ONE_PRESETS[0].model
  )
  const [longContext, setLongContext] = useState(false)
  const [images, setImages] = useState(false)
  const [mode, setMode] = useState<DocumentMode>('visual')
  const [jsonText, setJsonText] = useState(() =>
    formatDocument(SYSTEM_ONE_PRESETS[0].model)
  )
  const [jsonMessage, setJsonMessage] = useState('')
  const [problems, setProblems] = useState<SystemOneProblem[]>([])
  const [errorMessage, setErrorMessage] = useState('')
  const [isRunning, setIsRunning] = useState(false)
  const [result, setResult] = useState<SystemOneRun>()

  const modelsQuery = useQuery({
    queryKey: ['playground', 'systemone-models', props.userId, group],
    queryFn: ({ signal }) => listSystemOneModels(group, signal),
    retry: false,
    meta: { errorToast: false },
  })
  const models = modelsQuery.data ?? []
  const modelNames = models.map((model) => model.name)
  const selectedModel = modelNames.includes(visual.model)
    ? visual.model
    : (modelNames[0] ?? '')
  const modelsLoading = modelsQuery.isPending || modelsQuery.isFetching

  useEffect(() => {
    if (selectedModel && selectedModel !== visual.model) {
      setVisual((current) => ({ ...current, model: selectedModel }))
    }
  }, [selectedModel, visual.model])

  // The visual view is the source of truth, so its JSON follows every edit.
  // The JSON view only regenerates once an edit has been applied.
  useEffect(() => {
    if (mode === 'visual') setJsonText(formatDocument(visual))
  }, [visual, mode])

  useEffect(() => () => pending.current?.abort(), [])

  const visualDocument = useMemo(() => visualToDocument(visual), [visual])
  // Parsed once per keystroke rather than per render: the document the memo
  // below validates must keep its identity while nothing has been edited.
  const jsonDraft = useMemo(
    () => (mode === 'json' ? parseDocumentJson(jsonText) : null),
    [mode, jsonText]
  )
  const sentDocument = jsonDraft?.ok ? jsonDraft.value : visualDocument
  // The answer is read against the request that was sent, not against the
  // draft as it stands now: editing a question or replacing an image after a
  // run must not relabel the answer that is on screen.
  const answered = useMemo(
    () =>
      result?.ok
        ? parseAnswered(result.body, result.submission.document)
        : null,
    [result]
  )
  // A run that failed shows no answer, so its files get no URL at all.
  const partUrls = usePartUrls(result?.ok ? result.submission.parts : NO_PARTS)
  const questionParts = useMemo(
    () =>
      result?.ok
        ? resolveQuestionImageParts(result.submission.document)
        : new Map<string, string>(),
    [result]
  )
  const imagesByQuestion = useMemo(
    () =>
      new Map(
        [...questionParts].flatMap(([name, part]) => {
          const url = partUrls.get(part)
          return url ? [[name, url] as const] : []
        })
      ),
    [questionParts, partUrls]
  )
  // The one image a request carried keeps the single `image` prop the card
  // draws a box on; a question that named its own image gets that one.
  const onlyPart = result?.ok
    ? submittedImagePart(result.submission.document)
    : undefined
  const image = onlyPart ? partUrls.get(onlyPart) : undefined

  const documentProblems = useMemo(() => {
    if (jsonDraft && !jsonDraft.ok) return []
    const document = jsonDraft ? jsonDraft.value : visualDocument
    const next = systemOneProblems(document, visual.assets, {
      longContext,
      imagesEnabled: images,
    })
    // The JSON view has no name field to report a duplicate on, so the
    // builder-only checks apply while the visual view is open.
    if (!jsonDraft) next.unshift(...visualModelProblems(visual))
    return next
  }, [jsonDraft, visualDocument, visual, longContext, images])
  const shownProblems = problems.length > 0 ? problems : documentProblems
  // A problem that names a question or an asset belongs on that card; the
  // cards are only on screen in the visual view, so the JSON view falls back
  // to listing everything. The state field always shows its own.
  const cardProblems =
    mode === 'visual'
      ? shownProblems.filter(
          (item) =>
            (item.loc[0] === 'questions' || item.loc[0] === 'assets') &&
            typeof item.loc[1] === 'string'
        )
      : []
  const questionProblems = problemsByName(cardProblems, 'questions')
  const assetProblems = problemsByName(cardProblems, 'assets')
  const stateProblems = shownProblems.filter((item) => item.loc[0] === 'state')
  const alertProblems = shownProblems.filter(
    (item) => item.loc[0] !== 'state' && !cardProblems.includes(item)
  )

  const parts = documentParts(sentDocument, visual.assets)
  const curl = buildCurlCommand({
    path: SYSTEM_ONE_PUBLIC_DECISION_PATH,
    payload: sentDocument,
    baseUrl: window.location.origin,
    longContext,
    images,
    files: parts.map((entry) => ({
      part: entry.part,
      path: `./${entry.file.name}`,
    })),
  })

  let modelStatus = ''
  if (modelsLoading) {
    modelStatus = t('Loading System One models...')
  } else if (modelsQuery.isError) {
    modelStatus = t('Failed to load System One models.')
  } else if (models.length === 0) {
    modelStatus = t('No System One models available for this group.')
  }

  function applyPreset(index: number) {
    setVisual({ ...SYSTEM_ONE_PRESETS[index].model, model: selectedModel })
    setMode('visual')
    setJsonMessage('')
    setProblems([])
    setErrorMessage('')
  }

  function convertJson(parsed: SystemOneJsonObject): boolean {
    const converted = documentToVisual(parsed, filesByPart(visual))
    if (!converted.ok) {
      setJsonMessage(
        t(
          'The visual editor cannot represent this field, so it stays as JSON: {{field}}',
          { field: converted.field }
        )
      )
      return false
    }
    setVisual(converted.model)
    setJsonMessage('')
    setProblems([])
    return true
  }

  function changeMode(next: DocumentMode) {
    if (next === mode) return
    if (next === 'visual') {
      const parsed = parseDocumentJson(jsonText)
      if (!parsed.ok) {
        setJsonMessage(
          t('Fix the JSON before switching to Visual: it is not a JSON object.')
        )
        return
      }
      if (convertJson(parsed.value)) setMode('visual')
      return
    }
    setJsonText(formatDocument(visual))
    setJsonMessage('')
    setMode('json')
  }

  function changeJson(text: string) {
    setJsonText(text)
    setJsonMessage('')
    setProblems([])
  }

  /** Reports what the relay would reject, without leaving the JSON view. */
  function validateJson() {
    if (mode !== 'json') return
    const parsed = parseDocumentJson(jsonText)
    if (!parsed.ok) {
      setJsonMessage(t('Fix the JSON before running: it is not a JSON object.'))
      setProblems([])
      return
    }
    const next = systemOneProblems(parsed.value, visual.assets, {
      longContext,
      imagesEnabled: images,
    })
    setProblems(next)
    setJsonMessage('')
    if (next.length === 0) {
      setJsonMessage(t('The request passes the local checks.'))
    }
  }

  function changeAssets(assets: SystemOneVisualModel['assets']) {
    setVisual((current) => ({ ...current, assets }))
    setProblems([])
    if (assets.length > 0) setImages(true)
  }

  async function handleRun(event: React.FormEvent) {
    event.preventDefault()
    if (isRunning) return

    let document = visualDocument
    if (mode === 'json') {
      const parsed = parseDocumentJson(jsonText)
      if (!parsed.ok) {
        setJsonMessage(
          t('Fix the JSON before running: it is not a JSON object.')
        )
        return
      }
      document = parsed.value
    }

    const nextProblems = systemOneProblems(document, visual.assets, {
      longContext,
      imagesEnabled: images,
    })
    if (mode === 'visual') {
      nextProblems.unshift(...visualModelProblems(visual))
    }
    setProblems(nextProblems)
    if (nextProblems.length > 0) return

    pending.current?.abort()
    const controller = new AbortController()
    pending.current = controller
    // The same document and files are both sent and kept with the response, so
    // the answer is later read against exactly what this run submitted.
    const submission: SystemOneSubmission = {
      document,
      parts: documentParts(document, visual.assets),
    }
    setIsRunning(true)
    setErrorMessage('')
    try {
      const response = await runSystemOneRequest(
        {
          document: submission.document,
          parts: submission.parts,
          group,
          longContext,
          images,
        },
        controller.signal
      )
      if (controller.signal.aborted) return
      setResult({ ...response, submission })
      const parsed = parseProblems(response.body)
      setProblems(parsed.problems)
      if (parsed.message) setErrorMessage(parsed.message)
    } catch (error) {
      if (!controller.signal.aborted) {
        setErrorMessage(
          error instanceof Error ? error.message : t('Request failed')
        )
      }
    } finally {
      if (!controller.signal.aborted) setIsRunning(false)
    }
  }

  return (
    <WorkbenchLayout
      toolbar={
        <form
          aria-label={t('System One')}
          onSubmit={(event) => void handleRun(event)}
          className='flex flex-wrap items-end gap-3'
        >
          <PlaygroundGroupSelect
            value={group}
            onChange={setGroup}
            disabled={isRunning}
            className='w-40'
          />
          <Field className='min-w-40 flex-1'>
            <FieldLabel htmlFor={`${id}-model`}>{t('Model')}</FieldLabel>
            <NativeSelect
              id={`${id}-model`}
              value={selectedModel}
              disabled={modelsLoading || isRunning}
              aria-describedby={`${id}-model-status`}
              onChange={(event) => {
                const model = event.currentTarget.value
                setVisual((current) => ({ ...current, model }))
              }}
            >
              {models.length === 0 && <NativeSelectOption value='' />}
              {models.map((model) => (
                <NativeSelectOption key={model.name} value={model.name}>
                  {model.name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            <FieldDescription id={`${id}-model-status`} role='status'>
              {modelStatus}
            </FieldDescription>
          </Field>
          <div className='flex items-center gap-2'>
            {modelsQuery.isError && !modelsLoading && (
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => void modelsQuery.refetch()}
              >
                {t('Retry')}
              </Button>
            )}
            <Button type='submit' disabled={isRunning || !selectedModel}>
              {isRunning ? t('Running...') : t('Run')}
            </Button>
          </div>
        </form>
      }
      request={
        <>
          <div className='flex flex-wrap items-center gap-2'>
            {SYSTEM_ONE_PRESETS.map((preset, index) => (
              <Button
                key={preset.id}
                type='button'
                variant='outline'
                size='xs'
                disabled={isRunning}
                onClick={() => applyPreset(index)}
              >
                {preset.label}
              </Button>
            ))}
          </div>

          <Field data-invalid={stateProblems.length > 0}>
            <FieldLabel htmlFor={`${id}-state`}>
              {t('State (text or JSON)')}
            </FieldLabel>
            <Textarea
              id={`${id}-state`}
              rows={4}
              value={stateToText(visual.state)}
              disabled={isRunning}
              onChange={(event) => {
                // Read the typed text into its document value once, here; the
                // rest of the page only ever reads `visual.state` back.
                const state = stateFromText(event.currentTarget.value)
                setVisual((current) => ({ ...current, state }))
              }}
            />
            {stateProblems.map((item) => (
              <FieldDescription
                key={`${item.loc.join('.')}:${item.message}`}
                className='text-destructive'
              >
                {problemText(item, t)}
              </FieldDescription>
            ))}
          </Field>

          <DocumentEditor
            mode={mode}
            jsonText={jsonText}
            jsonMessage={jsonMessage}
            questions={visual.questions}
            assets={visual.assets}
            disabled={isRunning}
            questionProblems={questionProblems}
            assetProblems={assetProblems}
            onModeChange={changeMode}
            onJsonTextChange={changeJson}
            onQuestionsChange={(questions) => {
              setVisual((current) => ({ ...current, questions }))
              setProblems([])
              if (questions.some((question) => question.type === 'box')) {
                setImages(true)
              }
            }}
            onAssetsChange={changeAssets}
          />

          {mode === 'json' && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='self-start'
              disabled={isRunning}
              onClick={validateJson}
            >
              {t('Validate JSON')}
            </Button>
          )}

          <div className='flex flex-wrap items-center gap-4'>
            <div className='flex items-center gap-2'>
              <Switch
                id={`${id}-long-context`}
                checked={longContext}
                disabled={isRunning}
                onCheckedChange={setLongContext}
                nativeButton
                render={<button type='button' />}
              />
              <FieldLabel htmlFor={`${id}-long-context`}>
                {t('Long context')}
              </FieldLabel>
            </div>
            <div className='flex items-center gap-2'>
              <Switch
                id={`${id}-images`}
                checked={images}
                disabled={isRunning}
                onCheckedChange={setImages}
                nativeButton
                render={<button type='button' />}
              />
              <FieldLabel htmlFor={`${id}-images`}>{t('Images')}</FieldLabel>
            </div>
          </div>

          {alertProblems.length > 0 && (
            <Alert variant='destructive'>
              <AlertDescription>
                <ul className='flex flex-col gap-1'>
                  {alertProblems.map((item) => (
                    <li key={`${item.loc.join('.')}:${item.message}`}>
                      {problemText(item, t)}
                    </li>
                  ))}
                </ul>
              </AlertDescription>
            </Alert>
          )}

          {documentProblems.length === 0 && problems.length === 0 && (
            <p className='text-muted-foreground text-xs'>
              {t('The request passes the local checks.')}
            </p>
          )}
        </>
      }
      response={
        <>
          {errorMessage && (
            <Alert variant='destructive'>
              <AlertDescription>{errorMessage}</AlertDescription>
            </Alert>
          )}
          <ResponseViewer
            pending={isRunning}
            response={
              result
                ? {
                    status: result.status,
                    ok: result.ok,
                    durationMs: result.durationMs,
                    inputTokens: answered?.inputTokens,
                    outputTokens: answered?.outputTokens,
                  }
                : undefined
            }
            body={result?.rawText}
            model={answered?.model || undefined}
            curl={curl}
            formatted={
              answered ? (
                <DecisionResult
                  {...{
                    answered,
                    image,
                    images: imagesByQuestion,
                  }}
                />
              ) : undefined
            }
          />
        </>
      }
    />
  )
}
