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
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import {
  decisionProtocols,
  type DecisionProtocol,
} from '@/lib/decision-protocols'

import { buildCurlCommand } from '../lib/curl-builder'
import {
  decisionDocument,
  decisionResult,
  readImage,
  type NativeProtocol,
} from '../lib/decision-document'
import {
  parseProblems,
  runSystemOneRequest,
  type SystemOneRunResult,
} from '../lib/systemone-request'
import {
  SYSTEM_ONE_PRESETS,
  isJsonObject,
  parseDocumentJson,
  type SystemOneJsonObject,
} from '../lib/systemone-schema'
import {
  ConversionPreview,
  DecisionCost,
  ProtocolPicker,
  PreviewResult,
} from './decision-controls'
import { PlaygroundGroupSelect } from './shared/playground-group-select'
import { ResponseViewer } from './shared/response-viewer'
import { WorkbenchLayout } from './shared/workbench-layout'
import { DecisionResult } from './systemone/decision-result'
import { QuestionBuilder } from './systemone/question-builder'

type NativeDecisionProps = {
  protocol: NativeProtocol
  onProtocolChange: (protocol: DecisionProtocol) => void
  model: string
  models: string[]
  setModel: (model: string) => void
  group: string
  onGroupChange: (group: string) => void
  loading: boolean
}

const preset = SYSTEM_ONE_PRESETS[0].model

export function NativeDecision(props: NativeDecisionProps) {
  const { protocol, model } = props
  const { t } = useTranslation()
  const [text, setText] = useState(
    preset.state.kind === 'string' ? preset.state.text : ''
  )
  const [questions, setQuestions] = useState(preset.questions)
  const [images, setImages] = useState<{ id: number; uri: string }[]>([])
  const nextImage = useRef(0)
  const [json, setJson] = useState<string>()
  const [raw, setRaw] = useState(false)
  const [error, setError] = useState('')
  const [running, setRunning] = useState(false)
  const [preview, setPreview] = useState<unknown>()
  const [result, setResult] = useState<
    SystemOneRunResult & { submitted: SystemOneJsonObject }
  >()
  const pending = useRef<AbortController | null>(null)
  useEffect(() => () => pending.current?.abort(), [])
  const visual = useMemo(
    () =>
      decisionDocument(protocol, {
        model,
        text,
        images: images.map((item) => item.uri),
        questions,
      }),
    [protocol, model, text, images, questions]
  )
  const jsonText = json ?? JSON.stringify(visual, null, 2)
  const parsed = raw ? parseDocumentJson(jsonText) : null
  const document = parsed?.ok ? parsed.value : visual
  const answered = result?.ok
    ? decisionResult(result.body, result.submitted)
    : null
  const refused =
    isJsonObject(result?.body) && Array.isArray(result.body.answers)
      ? result.body.answers.flatMap((entry, index) =>
          isJsonObject(entry) && entry.type === 'refusal' ? [index + 1] : []
        )
      : []
  const path =
    protocol === 'openai_decisions' ? '/v1/decisions' : '/v1beta/decisions'
  const curl = buildCurlCommand({
    path,
    payload: document,
    baseUrl: window.location.origin,
  })

  async function perform(work: (signal: AbortSignal) => Promise<void>) {
    if (running) return
    const controller = new AbortController()
    pending.current = controller
    setRunning(true)
    setError('')
    setPreview(undefined)
    try {
      await work(controller.signal)
    } catch (reason) {
      if (!controller.signal.aborted) {
        setError(reason instanceof Error ? reason.message : t('Request failed'))
      }
    } finally {
      if (!controller.signal.aborted) setRunning(false)
    }
  }

  async function submit(previewTarget?: DecisionProtocol) {
    if (parsed && !parsed.ok) {
      setError(t('Fix the JSON before running: it is not a JSON object.'))
      return
    }
    if (
      !raw &&
      protocol === 'gemini_decisions' &&
      new Set(questions.map((question) => question.name)).size !==
        questions.length
    ) {
      setError(t('Two questions share one name.'))
      return
    }
    if (
      !raw &&
      questions.some(
        (question) =>
          question.type === 'choice' &&
          new Set(question.options.map((option) => option.name)).size !==
            question.options.length
      )
    ) {
      setError(t('Use JSON for this request.'))
      return
    }
    await perform(async (signal) => {
      const response = await runSystemOneRequest(
        {
          document,
          protocol,
          previewTarget,
          group: props.group,
          images: false,
          longContext: false,
          parts: [],
        },
        signal
      )
      if (signal.aborted) return
      if (previewTarget) {
        setPreview(response.body)
        return
      }
      setResult({ ...response, submitted: document })
      if (!response.ok) {
        setError(parseProblems(response.body).message || t('Request failed'))
      }
    })
  }

  return (
    <WorkbenchLayout
      toolbar={
        <form
          aria-label={decisionProtocols[protocol]}
          className='flex flex-wrap items-end gap-3'
          onSubmit={(event) => {
            event.preventDefault()
            void submit()
          }}
        >
          <ProtocolPicker
            value={protocol}
            onChange={props.onProtocolChange}
            disabled={running}
          />
          <PlaygroundGroupSelect
            value={props.group}
            onChange={props.onGroupChange}
            disabled={running}
            className='w-40'
          />
          <Field className='min-w-40 flex-1'>
            <FieldLabel>{t('Model')}</FieldLabel>
            <NativeSelect
              aria-label={t('Model')}
              value={model}
              disabled={running || props.loading || raw}
              onChange={(event) => props.setModel(event.currentTarget.value)}
            >
              {props.models.map((name) => (
                <NativeSelectOption key={name} value={name}>
                  {name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </Field>
          <Button type='submit' disabled={running || !model}>
            {running ? t('Running...') : t('Run')}
          </Button>
        </form>
      }
      request={
        <>
          <Tabs
            value={raw ? 'json' : 'visual'}
            onValueChange={(value) => setRaw(value === 'json')}
          >
            <TabsList>
              <TabsTrigger value='visual'>{t('Visual')}</TabsTrigger>
              <TabsTrigger value='json'>{t('JSON')}</TabsTrigger>
            </TabsList>
            <TabsContent value='visual' className='space-y-4'>
              <Field>
                <FieldLabel>{t('Input')}</FieldLabel>
                <Textarea
                  rows={4}
                  value={text}
                  aria-label={t('Input')}
                  disabled={running}
                  onChange={(event) => setText(event.currentTarget.value)}
                />
              </Field>
              <Field>
                <FieldLabel>{t('Add image')}</FieldLabel>
                <Input
                  type='file'
                  aria-label={t('Add image')}
                  multiple
                  accept='image/png,image/jpeg,image/webp'
                  disabled={running}
                  onChange={(event) => {
                    const files = [...(event.currentTarget.files ?? [])]
                    event.currentTarget.value = ''
                    void perform(async (signal) => {
                      const total = files.reduce(
                        (size, file) => size + 4 * Math.ceil(file.size / 3),
                        images.reduce(
                          (length, item) => length + item.uri.length,
                          0
                        )
                      )
                      if (total > 32 * 1024 * 1024) {
                        throw new Error(t('Request too large'))
                      }
                      const next = await Promise.all(
                        files.map(async (file) => ({
                          id: nextImage.current++,
                          uri: await readImage(file, signal),
                        }))
                      )
                      if (!signal.aborted) {
                        setImages((current) => [...current, ...next])
                      }
                    })
                  }}
                />
              </Field>
              {images.length > 0 && (
                <div className='flex flex-wrap gap-2'>
                  {images.map(({ id, uri }, index) => (
                    <Button
                      key={id}
                      variant='outline'
                      className='h-16'
                      disabled={running}
                      onClick={() =>
                        setImages(
                          images.filter((_, position) => position !== index)
                        )
                      }
                    >
                      <img src={uri} alt='' className='size-12 object-cover' />
                      {t('Remove')}
                    </Button>
                  ))}
                </div>
              )}
              <QuestionBuilder
                native={protocol}
                disabled={running}
                questions={questions}
                onChange={setQuestions}
                problems={new Map()}
              />
            </TabsContent>
            <TabsContent value='json' className='space-y-2'>
              <Textarea
                rows={22}
                spellCheck={false}
                className='min-h-80 font-mono text-xs'
                aria-label={t('Request JSON')}
                value={jsonText}
                onChange={(event) => setJson(event.currentTarget.value)}
                disabled={running}
              />
              {json !== undefined && (
                <Button
                  variant='outline'
                  disabled={running}
                  onClick={() => setJson(undefined)}
                >
                  {t('Reset')}
                </Button>
              )}
            </TabsContent>
          </Tabs>
          <ConversionPreview
            disabled={running || !model}
            defaultTarget='systemone'
            onPreview={(target) => void submit(target)}
          />
        </>
      }
      response={
        <>
          {error && (
            <p role='alert' className='text-destructive text-sm'>
              {error}
            </p>
          )}
          {preview !== undefined && <PreviewResult body={preview} />}
          <DecisionCost quota={result?.quota} />
          {refused.length > 0 && (
            <p role='status'>
              {t('Content refused')} {refused.join(', ')}
            </p>
          )}
          <ResponseViewer
            pending={running}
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
            model={answered?.model}
            curl={curl}
            formatted={
              answered ? <DecisionResult answered={answered} /> : undefined
            }
          />
        </>
      }
    />
  )
}
