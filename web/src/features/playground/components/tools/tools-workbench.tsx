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
import { zodResolver } from '@hookform/resolvers/zod'
import { useEffect, useId, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { FetchSummarySwitch } from '@/features/tools-api/components/fetch-summary-switch'
import {
  TOOL_CONTRACTS,
  TOOL_ENDPOINTS,
} from '@/features/tools-api/lib/group-policies'

import { buildCurlCommand } from '../../lib/curl-builder'
import {
  buildToolPayload,
  runToolRequest,
  toolsFormSchema,
  withFetchRange,
  type ToolResponse,
  type ToolsFormInput,
  type ToolsFormValues,
} from '../../lib/tools-request'
import { PlaygroundGroupSelect } from '../shared/playground-group-select'
import { ResponseViewer, type ResponseStatus } from '../shared/response-viewer'
import { WorkbenchLayout } from '../shared/workbench-layout'
import { readToolAnswer, type ToolAnswer } from './tool-answer'
import { ToolFetchedPage } from './tool-fetched-page'
import { ToolSourceCards } from './tool-source-cards'

/** One starting point per endpoint, offered before any request has run. */
const EXAMPLES: Record<
  ToolsFormValues['endpoint'],
  { input: string; model?: string }
> = {
  'tools/search': { input: 'New API documentation' },
  'tools/fetch': { input: 'https://example.com/' },
  'alpha/search': { input: 'New API documentation', model: 'gpt-5-codex' },
  'moonshot/search': { input: 'New API documentation' },
  'moonshot/fetch': { input: 'https://example.com/' },
}

function statusOf(result: ToolResponse): ResponseStatus {
  return { status: result.status, ok: result.ok, durationMs: result.durationMs }
}

/**
 * The body the cURL tab previews. The form holds numbers as text, so they are
 * read back here rather than after a submit: the tab shows the request a reader
 * would send with the fields as they stand.
 */
function previewPayload(values: ToolsFormInput): unknown {
  const numberOrUndefined = (text: string | undefined) => {
    if (!text?.trim()) return undefined
    const value = Number(text)
    return Number.isFinite(value) ? value : undefined
  }
  return buildToolPayload({
    endpoint: values.endpoint,
    input: values.input,
    model: values.model,
    offset: numberOrUndefined(values.offset),
    maxChars: numberOrUndefined(values.maxChars),
    includeLinks: values.includeLinks,
    summary: values.summary,
  })
}

/**
 * The Tools workbench of the console playground: build one request on the left,
 * read the answer on the right.
 *
 * The dashboard session authenticates every request and the chosen group rides
 * in the `X-Playground-Group` header, so this workbench holds no API key and
 * never reads one.
 */
export function ToolsWorkbench(props: {
  endpoint: ToolsFormValues['endpoint']
  group: string
  model?: string
}) {
  const { t } = useTranslation()
  const id = useId()
  const pending = useRef<AbortController | null>(null)
  const [group, setGroup] = useState(props.group)
  const [answered, setAnswered] = useState<{
    endpoint: ToolsFormValues['endpoint']
    /** The URL the answer was read from, so a range read reuses it. */
    url: string
    /** The range that answer held, when it was a range. */
    offset?: number
    maxChars?: number
    response: ToolResponse
  }>()
  const [failure, setFailure] = useState('')
  const [pendingRequest, setPendingRequest] = useState(false)
  const form = useForm<ToolsFormInput, unknown, ToolsFormValues>({
    resolver: zodResolver(toolsFormSchema),
    defaultValues: {
      endpoint: props.endpoint,
      input: '',
      model: props.model ?? '',
      offset: '',
      maxChars: '',
      includeLinks: undefined,
    },
  })
  const endpoint = form.watch('endpoint')
  const includeLinks = form.watch('includeLinks')
  const values = form.watch()
  const fetchEndpoint = endpoint.endsWith('/fetch')
  const toolsFetch = endpoint === 'tools/fetch'
  const { errors } = form.formState
  const inputError = fetchEndpoint
    ? t('Enter an HTTP or HTTPS URL without credentials.')
    : t('Enter a search query.')

  useEffect(() => () => pending.current?.abort(), [])

  /** Sends one Tools request and shows its answer; every range read reuses it. */
  async function submit(submitted: ToolsFormValues): Promise<void> {
    if (pending.current) return
    setAnswered(undefined)
    setFailure('')
    setPendingRequest(true)
    const controller = new AbortController()
    pending.current = controller
    try {
      const response = await runToolRequest(submitted, group, controller.signal)
      if (!controller.signal.aborted) {
        setAnswered({
          endpoint: submitted.endpoint,
          url: submitted.input,
          offset: submitted.offset,
          maxChars: submitted.maxChars,
          response,
        })
      }
    } catch (error) {
      if (!controller.signal.aborted) {
        setFailure(error instanceof Error ? error.message : t('Request failed'))
      }
    } finally {
      pending.current = null
      if (!controller.signal.aborted) setPendingRequest(false)
    }
  }

  /**
   * Reads another range of the page already answered.
   *
   * `tools/fetch` names the range in its body; `moonshot/fetch` reads only the
   * URL, so the range travels in the fragment. Both go through `submit`, which
   * is the one path that authenticates and bills a Tools request. The address
   * is the one the shown answer came from, not whatever the field holds now, so
   * a range read always continues the page on screen.
   */
  async function readRange(offset: number, maxChars: number): Promise<void> {
    if (!answered) return
    form.setValue('summary', false)
    form.setValue('offset', String(offset))
    form.setValue('maxChars', String(maxChars))
    const url =
      answered.endpoint === 'moonshot/fetch'
        ? withFetchRange(answered.url, offset, maxChars)
        : answered.url
    if (answered.endpoint === 'moonshot/fetch') form.setValue('input', url)
    await submit({
      endpoint: answered.endpoint,
      input: url,
      model: values.model,
      offset,
      maxChars,
      includeLinks: includeLinks ?? undefined,
    })
  }

  function applyExample(name: ToolsFormValues['endpoint']): void {
    const example = EXAMPLES[name]
    form.setValue('endpoint', name)
    form.setValue('model', example.model ?? '')
    form.setValue('input', example.input)
  }

  const result = answered?.response
  // The answer is read against the endpoint that produced it, not the one the
  // form now shows, so switching endpoints keeps the last answer readable.
  const answer = answered
    ? readToolAnswer(answered.response, answered.endpoint)
    : undefined

  return (
    <WorkbenchLayout
      request={
        <form
          aria-labelledby={`${id}-title`}
          aria-busy={pendingRequest}
          method='post'
          noValidate
          className='flex flex-col gap-4'
          onSubmit={(event) => {
            event.preventDefault()
            event.stopPropagation()
            void form.handleSubmit(submit)(event)
          }}
        >
          <div>
            <h2 id={`${id}-title`} className='font-semibold'>
              {t('Test Tools API')}
            </h2>
            <FieldDescription>
              {group
                ? t('Billed to the {{group}} group and may incur charges.', {
                    group,
                  })
                : t('Billed to your user group and may incur charges.')}
            </FieldDescription>
          </div>
          <FieldGroup>
            <PlaygroundGroupSelect
              value={group}
              onChange={setGroup}
              allGroups
              disabled={pendingRequest}
            />
            <Field>
              <FieldLabel htmlFor={`${id}-endpoint`}>
                {t('Endpoint')}
              </FieldLabel>
              <NativeSelect
                id={`${id}-endpoint`}
                className='w-full'
                disabled={pendingRequest}
                {...form.register('endpoint')}
              >
                {TOOL_CONTRACTS.map((contract) => (
                  <NativeSelectOption key={contract} value={contract}>
                    {TOOL_ENDPOINTS[contract]}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </Field>
            {endpoint === 'alpha/search' && (
              <Field data-invalid={!!errors.model}>
                <FieldLabel htmlFor={`${id}-model`}>{t('Model')}</FieldLabel>
                <Input
                  id={`${id}-model`}
                  aria-invalid={!!errors.model}
                  disabled={pendingRequest}
                  aria-describedby={
                    errors.model ? `${id}-model-error` : undefined
                  }
                  {...form.register('model')}
                />
                {errors.model && (
                  <FieldError id={`${id}-model-error`}>
                    {t('Enter an Alpha Search model.')}
                  </FieldError>
                )}
              </Field>
            )}
            <Field data-invalid={!!errors.input}>
              <FieldLabel htmlFor={`${id}-input`}>
                {fetchEndpoint ? t('URL') : t('Search query')}
              </FieldLabel>
              <Input
                id={`${id}-input`}
                type={fetchEndpoint ? 'url' : 'search'}
                aria-invalid={!!errors.input}
                disabled={pendingRequest}
                aria-describedby={
                  errors.input ? `${id}-input-error` : undefined
                }
                {...form.register('input')}
              />
              {errors.input && (
                <FieldError id={`${id}-input-error`}>{inputError}</FieldError>
              )}
            </Field>
            {toolsFetch && (
              <>
                <FetchSummarySwitch
                  disabled={pendingRequest}
                  checked={!!values.summary}
                  onChange={(checked) => {
                    form.setValue('summary', checked)
                    if (checked) {
                      form.setValue('offset', '')
                      form.setValue('maxChars', '')
                      form.clearErrors(['offset', 'maxChars'])
                    }
                  }}
                />
                <Field data-invalid={!!errors.offset}>
                  <FieldLabel htmlFor={`${id}-offset`}>
                    {t('Offset')}
                  </FieldLabel>
                  <Input
                    id={`${id}-offset`}
                    inputMode='numeric'
                    placeholder='0'
                    aria-invalid={!!errors.offset}
                    disabled={pendingRequest || values.summary}
                    aria-describedby={
                      errors.offset ? `${id}-offset-error` : `${id}-offset-hint`
                    }
                    {...form.register('offset')}
                  />
                  {errors.offset ? (
                    <FieldError id={`${id}-offset-error`}>
                      {t('Enter a whole number of at least 0.')}
                    </FieldError>
                  ) : (
                    <FieldDescription id={`${id}-offset-hint`}>
                      {t('The character the answer starts at.')}
                    </FieldDescription>
                  )}
                </Field>
                <Field data-invalid={!!errors.maxChars}>
                  <FieldLabel htmlFor={`${id}-max-chars`}>
                    {t('Max chars')}
                  </FieldLabel>
                  <Input
                    id={`${id}-max-chars`}
                    inputMode='numeric'
                    placeholder='24000'
                    aria-invalid={!!errors.maxChars}
                    disabled={pendingRequest || values.summary}
                    aria-describedby={
                      errors.maxChars
                        ? `${id}-max-chars-error`
                        : `${id}-max-chars-hint`
                    }
                    {...form.register('maxChars')}
                  />
                  {errors.maxChars ? (
                    <FieldError id={`${id}-max-chars-error`}>
                      {t('Enter a whole number between 1 and 400000.')}
                    </FieldError>
                  ) : (
                    <FieldDescription id={`${id}-max-chars-hint`}>
                      {t('How many characters one answer holds.')}
                    </FieldDescription>
                  )}
                </Field>
                <Field orientation='horizontal'>
                  <Switch
                    id={`${id}-include-links`}
                    nativeButton
                    render={<button type='button' />}
                    checked={includeLinks === true}
                    disabled={pendingRequest}
                    onCheckedChange={(checked) =>
                      form.setValue('includeLinks', checked)
                    }
                  />
                  <FieldContent>
                    <FieldLabel htmlFor={`${id}-include-links`}>
                      {t('Include links')}
                    </FieldLabel>
                    <FieldDescription>
                      {t("Keep the page's link list in the answer.")}
                    </FieldDescription>
                  </FieldContent>
                </Field>
              </>
            )}
            {endpoint === 'moonshot/fetch' && (
              <FieldDescription>
                {t('Read a range by adding #offset=N&max_chars=M to the URL.')}
              </FieldDescription>
            )}
            <Button type='submit' disabled={pendingRequest}>
              {pendingRequest ? t('Sending...') : t('Send request')}
            </Button>
          </FieldGroup>
          {failure && (
            <Alert variant='destructive'>
              <AlertDescription>{failure}</AlertDescription>
            </Alert>
          )}
        </form>
      }
      response={
        <ResponseViewer
          response={result ? statusOf(result) : undefined}
          body={result?.body}
          curl={buildCurlCommand({
            path: TOOL_ENDPOINTS[endpoint],
            payload: previewPayload(values),
            baseUrl: window.location.origin,
          })}
          pending={pendingRequest}
          formatted={
            result && answer ? (
              <ToolAnswerView
                answer={answer}
                result={result}
                onReadRange={(offset, maxChars) =>
                  void readRange(offset, maxChars)
                }
                busy={pendingRequest}
              />
            ) : undefined
          }
          empty={
            <div className='flex flex-col gap-3'>
              <p className='text-muted-foreground text-sm'>
                {t('Run a request to see its answer here.')}
              </p>
              <div className='flex flex-wrap gap-2'>
                {(Object.keys(EXAMPLES) as ToolsFormValues['endpoint'][]).map(
                  (name) => (
                    <Button
                      key={name}
                      type='button'
                      variant='outline'
                      size='xs'
                      onClick={() => applyExample(name)}
                    >
                      {TOOL_ENDPOINTS[name]}
                    </Button>
                  )
                )}
              </div>
            </div>
          }
        />
      }
    />
  )
}

function ToolAnswerView(props: {
  answer: ToolAnswer
  result: ToolResponse
  onReadRange: (offset: number, maxChars: number) => void
  busy: boolean
}) {
  const { t } = useTranslation()
  if (!props.result.ok) {
    return <p className='text-destructive text-sm'>{t('Request failed')}</p>
  }
  if (props.result.invalidFormat) {
    return (
      <p className='text-destructive text-sm'>
        {t('Unexpected response format')}
      </p>
    )
  }
  if (props.answer.kind === 'search') {
    return <ToolSourceCards results={props.answer.results} />
  }
  if (props.answer.kind === 'fetch') {
    return (
      <ToolFetchedPage
        page={props.answer.page}
        onReadRange={props.onReadRange}
        busy={props.busy}
      />
    )
  }
  if (props.result.empty) {
    return <p className='text-muted-foreground text-sm'>{t('Empty result')}</p>
  }
  return (
    <p className='text-muted-foreground text-sm'>
      {t('No structured view for this response.')}
    </p>
  )
}
