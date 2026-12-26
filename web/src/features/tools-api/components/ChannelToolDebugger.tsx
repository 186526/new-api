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
import { useEffect, useId, useRef, useState } from 'react'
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

import { TOOL_CONTRACTS, TOOL_ENDPOINTS } from '../lib/group-policies'
import { FETCH_RANGE, isHttpUrl } from '../lib/tool-call'
import {
  listDebugKeys,
  sendDebugToolRequest,
  type DebugToolResponse,
} from '../lib/tool-debug'
import { FetchSummarySwitch } from './fetch-summary-switch'

/**
 * The channel administrator's live Tools test.
 *
 * It deliberately keeps the API-key path: a saved channel is tested exactly as
 * a client reaches it, with a real key and the `-<channelId>` suffix that pins
 * the request to that channel. The console playground does not share this
 * component, because it authenticates with the dashboard session instead.
 */
export function ChannelToolDebugger(props: {
  userId: number
  endpoint: keyof typeof TOOL_ENDPOINTS
  group: string
  model?: string
  fixedChannelId?: number
}) {
  const { t } = useTranslation()
  const id = useId()
  const pending = useRef<AbortController | null>(null)
  const [result, setResult] = useState<DebugToolResponse>()
  const [failed, setFailed] = useState(false)
  const [group, setGroup] = useState(props.group)
  const [endpoint, setEndpoint] = useState(props.endpoint)
  const [model, setModel] = useState(props.model ?? '')
  const [input, setInput] = useState('')
  const [offset, setOffset] = useState('')
  const [maxChars, setMaxChars] = useState('')
  const [includeLinks, setIncludeLinks] = useState(false)
  const [summary, setSummary] = useState(false)
  const [keyId, setKeyId] = useState('')
  const [isSending, setIsSending] = useState(false)
  const [errors, setErrors] = useState<{
    model?: boolean
    input?: boolean
    offset?: boolean
    maxChars?: boolean
  }>({})
  const keys = useQuery({
    queryKey: ['tools-api', 'debug-keys', props.userId],
    queryFn: ({ signal }) => listDebugKeys(signal),
    retry: false,
    meta: { errorToast: false },
  })
  const fetchEndpoint = endpoint.endsWith('/fetch')
  const toolsFetch = endpoint === 'tools/fetch'
  const allKeys = keys.data ?? []
  const groups = [...new Set(allKeys.map((key) => key.group).filter(Boolean))]
  const options = group ? allKeys.filter((key) => key.group === group) : allKeys
  const inputError = fetchEndpoint
    ? t('Enter an HTTP or HTTPS URL without credentials.')
    : t('Enter a search query.')

  useEffect(() => () => pending.current?.abort(), [])

  /**
   * A range field as the number it names, or `undefined` when the reader left it
   * blank. A field the reader did fill is only accepted inside its bounds; that
   * check is `validRange`.
   */
  function readWholeNumber(text: string): number | undefined {
    return text.trim() ? Number(text) : undefined
  }

  function validRange(
    value: number | undefined,
    min: number,
    max: number
  ): boolean {
    if (value === undefined) return true
    return Number.isInteger(value) && value >= min && value <= max
  }

  function validate(): boolean {
    const next = {
      model: endpoint === 'alpha/search' && !model.trim(),
      input: !input.trim() || (fetchEndpoint && !isHttpUrl(input)),
      offset: false,
      maxChars: false,
    }
    if (toolsFetch) {
      next.offset = !validRange(
        readWholeNumber(offset),
        FETCH_RANGE.offsetMin,
        Number.MAX_SAFE_INTEGER
      )
      next.maxChars = !validRange(
        readWholeNumber(maxChars),
        FETCH_RANGE.maxCharsMin,
        FETCH_RANGE.maxCharsMax
      )
    }
    setErrors(next)
    return !next.model && !next.input && !next.offset && !next.maxChars
  }

  async function submit(): Promise<void> {
    if (pending.current || !validate()) return
    if (!options.some((key) => String(key.id) === keyId)) return
    setResult(undefined)
    setFailed(false)
    setIsSending(true)
    const controller = new AbortController()
    pending.current = controller
    try {
      const response = await sendDebugToolRequest(
        {
          endpoint,
          input: input.trim(),
          model: model.trim(),
          // The range members belong to `tools/fetch`; every other contract
          // ignores them, so they are left out rather than sent and discarded.
          ...(toolsFetch
            ? {
                offset: readWholeNumber(offset),
                maxChars: readWholeNumber(maxChars),
                includeLinks,
                summary,
              }
            : {}),
        },
        Number(keyId),
        controller.signal,
        props.fixedChannelId
      )
      if (!controller.signal.aborted) setResult(response)
    } catch {
      if (!controller.signal.aborted) setFailed(true)
    } finally {
      pending.current = null
      if (!controller.signal.aborted) setIsSending(false)
    }
  }

  return (
    <div className='flex flex-col gap-4'>
      <form
        aria-labelledby={`${id}-title`}
        aria-busy={isSending}
        method='post'
        noValidate
        onSubmit={(event) => {
          event.preventDefault()
          event.stopPropagation()
          void submit()
        }}
      >
        <FieldGroup>
          <div>
            <h2 id={`${id}-title`} className='font-semibold'>
              {t('Test saved channel')}
            </h2>
            <FieldDescription>
              {props.fixedChannelId === undefined
                ? t(
                    'Tool requests use your selected API key and may incur charges.'
                  )
                : t(
                    'Requests use saved channel #{{channelId}} and may incur charges.',
                    {
                      channelId: props.fixedChannelId,
                    }
                  )}
            </FieldDescription>
          </div>
          <Field>
            <FieldLabel htmlFor={`${id}-endpoint`}>{t('Endpoint')}</FieldLabel>
            <NativeSelect
              id={`${id}-endpoint`}
              className='w-full'
              value={endpoint}
              disabled={isSending}
              onChange={(event) => {
                setEndpoint(
                  event.currentTarget.value as keyof typeof TOOL_ENDPOINTS
                )
                setErrors({})
              }}
            >
              {TOOL_CONTRACTS.map((contract) => (
                <NativeSelectOption key={contract} value={contract}>
                  {TOOL_ENDPOINTS[contract]}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </Field>
          <Field>
            <FieldLabel htmlFor={`${id}-group`}>
              {t('Filter keys by group')}
            </FieldLabel>
            <NativeSelect
              id={`${id}-group`}
              name='group'
              className='w-full'
              value={group}
              disabled={isSending}
              onChange={(event) => {
                setGroup(event.currentTarget.value)
                setKeyId('')
              }}
            >
              <NativeSelectOption value=''>
                {t('All groups')}
              </NativeSelectOption>
              {group && !groups.includes(group) && (
                <NativeSelectOption value={group}>{group}</NativeSelectOption>
              )}
              {groups.map((name) => (
                <NativeSelectOption key={name} value={name}>
                  {name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </Field>
          <Field>
            <FieldLabel htmlFor={`${id}-key`}>{t('API Key')}</FieldLabel>
            <NativeSelect
              id={`${id}-key`}
              className='w-full'
              required
              value={keyId}
              disabled={keys.isPending || keys.isError || isSending}
              onChange={(event) => setKeyId(event.currentTarget.value)}
            >
              <NativeSelectOption value=''>
                {keys.isPending
                  ? t('Loading API keys...')
                  : t('Select an API key')}
              </NativeSelectOption>
              {options.map((key) => (
                <NativeSelectOption key={key.id} value={String(key.id)}>
                  {`${key.name} · ${key.group || t('Inherit user group')}`}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            {keys.isError && (
              <div className='flex flex-wrap items-center gap-2'>
                <FieldDescription>
                  {t('Failed to load API keys')}
                </FieldDescription>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  disabled={keys.isFetching}
                  onClick={() => void keys.refetch()}
                >
                  {t('Retry')}
                </Button>
              </div>
            )}
            {keys.isSuccess && !options.length && (
              <FieldDescription>
                {t('No enabled API keys match this group filter.')}
              </FieldDescription>
            )}
          </Field>
          {endpoint === 'alpha/search' && (
            <Field data-invalid={!!errors.model}>
              <FieldLabel htmlFor={`${id}-model`}>{t('Model')}</FieldLabel>
              <Input
                id={`${id}-model`}
                required
                value={model}
                disabled={isSending}
                aria-invalid={!!errors.model}
                aria-describedby={
                  errors.model ? `${id}-model-error` : undefined
                }
                onChange={(event) => setModel(event.currentTarget.value)}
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
              required
              value={input}
              disabled={isSending}
              aria-invalid={!!errors.input}
              aria-describedby={errors.input ? `${id}-input-error` : undefined}
              onChange={(event) => setInput(event.currentTarget.value)}
            />
            {errors.input && (
              <FieldError id={`${id}-input-error`}>{inputError}</FieldError>
            )}
          </Field>
          {toolsFetch && (
            <>
              <FetchSummarySwitch
                disabled={isSending}
                checked={summary}
                onChange={(checked) => {
                  setSummary(checked)
                  if (checked) {
                    setOffset('')
                    setMaxChars('')
                    setErrors((previous) => ({
                      ...previous,
                      offset: false,
                      maxChars: false,
                    }))
                  }
                }}
              />
              <Field data-invalid={!!errors.offset}>
                <FieldLabel htmlFor={`${id}-offset`}>{t('Offset')}</FieldLabel>
                <Input
                  id={`${id}-offset`}
                  inputMode='numeric'
                  placeholder='0'
                  value={offset}
                  disabled={isSending || summary}
                  aria-invalid={!!errors.offset}
                  aria-describedby={
                    errors.offset ? `${id}-offset-error` : undefined
                  }
                  onChange={(event) => setOffset(event.currentTarget.value)}
                />
                {errors.offset && (
                  <FieldError id={`${id}-offset-error`}>
                    {t('Enter a whole number of at least 0.')}
                  </FieldError>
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
                  value={maxChars}
                  disabled={isSending || summary}
                  aria-invalid={!!errors.maxChars}
                  aria-describedby={
                    errors.maxChars ? `${id}-max-chars-error` : undefined
                  }
                  onChange={(event) => setMaxChars(event.currentTarget.value)}
                />
                {errors.maxChars && (
                  <FieldError id={`${id}-max-chars-error`}>
                    {t('Enter a whole number between 1 and 400000.')}
                  </FieldError>
                )}
              </Field>
              <Field orientation='horizontal'>
                <Switch
                  id={`${id}-include-links`}
                  nativeButton
                  render={<button type='button' />}
                  checked={includeLinks}
                  disabled={isSending}
                  onCheckedChange={setIncludeLinks}
                />
                <FieldContent>
                  <FieldLabel htmlFor={`${id}-include-links`}>
                    {t('Include links')}
                  </FieldLabel>
                </FieldContent>
              </Field>
            </>
          )}
          <div>
            <Button
              type='submit'
              disabled={isSending || !options.length || !keyId}
            >
              {isSending ? t('Sending...') : t('Send request')}
            </Button>
          </div>
        </FieldGroup>
      </form>
      {failed && (
        <Alert variant='destructive'>
          <AlertDescription>
            {t(
              'Could not send the tool request. Check the API key and connection.'
            )}
          </AlertDescription>
        </Alert>
      )}
      <div role='status'>
        {result && (
          <div className='flex flex-wrap items-baseline gap-2'>
            <h2 className='font-semibold'>{t('Response')}</h2>
            <span className='text-muted-foreground'>HTTP {result.status}</span>
            {!result.ok && (
              <span className='text-destructive'>{t('Request failed')}</span>
            )}
            {result.empty && result.ok && (
              <span className='text-muted-foreground'>{t('Empty result')}</span>
            )}
            {result.invalidFormat && (
              <span className='text-destructive'>
                {t('Unexpected response format')}
              </span>
            )}
          </div>
        )}
      </div>
      {result?.body && (
        <pre className='bg-muted overflow-x-auto rounded-md p-4 text-sm break-words whitespace-pre-wrap'>
          <code data-format={result.format}>{result.body}</code>
        </pre>
      )}
    </div>
  )
}
