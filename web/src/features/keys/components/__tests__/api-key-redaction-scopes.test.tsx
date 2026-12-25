import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { createInstance } from 'i18next'
import { FormProvider, useForm } from 'react-hook-form'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  DEFAULT_REDACTION_CONFIG,
  getApiKeyFormDefaultValues,
  transformFormDataToPayload,
  type ApiKeyFormValues,
} from '../../lib/api-key-form'

const { ApiKeyRedactionSection } = await import('../api-key-redaction-section')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

function Harness(props: { onSubmit: (values: ApiKeyFormValues) => void }) {
  const form = useForm<ApiKeyFormValues>({
    defaultValues: {
      ...getApiKeyFormDefaultValues(false),
      name: 'Protected key',
      redaction_enabled: true,
      redaction_config: DEFAULT_REDACTION_CONFIG,
    },
  })
  return (
    <FormProvider {...form}>
      <form onSubmit={form.handleSubmit(props.onSubmit)}>
        <ApiKeyRedactionSection open />
        <button type='submit'>Submit</button>
      </form>
    </FormProvider>
  )
}

function renderSection(onSubmit = vi.fn()): void {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <Harness onSubmit={onSubmit} />
      </I18nextProvider>
    </QueryClientProvider>
  )
}

function openScopeGroup(): void {
  fireEvent.click(
    screen.getByRole('button', {
      name: 'Scopes, allowlist & response restore',
    })
  )
}

async function waitForScopes(): Promise<void> {
  await waitFor(() =>
    expect(screen.getAllByRole('checkbox').length).toBeGreaterThan(0)
  )
}

afterEach(() => {
  vi.restoreAllMocks()
})

test('lists all five request field scopes with the two new ones unchecked', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        available: true,
        max_custom_rules_per_key: 5,
        allow_response_restore: true,
      },
    },
  })
  renderSection()
  openScopeGroup()
  await waitForScopes()

  expect(screen.getByRole('checkbox', { name: 'User messages' })).toBeChecked()
  expect(
    screen.getByRole('checkbox', { name: 'Tool inputs and outputs' })
  ).toBeChecked()
  expect(
    screen.getByRole('checkbox', { name: 'System prompt' })
  ).not.toBeChecked()
  expect(
    screen.getByRole('checkbox', { name: 'Assistant messages' })
  ).not.toBeChecked()
  expect(
    screen.getByRole('checkbox', { name: 'Tool definitions' })
  ).not.toBeChecked()
})

test('submitting after checking the new scopes sends both as enabled', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/token/redaction/hook-scripts') {
      return {
        data: { success: true, data: { scripts: [], global: [], user: [] } },
      }
    }
    return {
      data: {
        success: true,
        data: {
          available: true,
          max_custom_rules_per_key: 5,
          allow_response_restore: true,
        },
      },
    }
  })
  const onSubmit = vi.fn()
  renderSection(onSubmit)
  openScopeGroup()
  await waitForScopes()

  fireEvent.click(screen.getByRole('checkbox', { name: 'Assistant messages' }))
  fireEvent.click(screen.getByRole('checkbox', { name: 'Tool definitions' }))
  fireEvent.click(screen.getByRole('button', { name: 'Submit' }))

  await waitFor(() => expect(onSubmit).toHaveBeenCalled())
  const payload = transformFormDataToPayload(onSubmit.mock.calls[0][0])
  expect(payload.redaction_config?.scopes).toEqual({
    user_messages: true,
    tool_io: true,
    system_prompt: false,
    assistant_messages: true,
    tool_definitions: true,
  })
})
