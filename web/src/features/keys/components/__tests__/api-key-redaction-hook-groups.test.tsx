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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { FormProvider, useForm } from 'react-hook-form'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  DEFAULT_REDACTION_CONFIG,
  getApiKeyFormDefaultValues,
  type ApiKeyFormValues,
} from '../../lib/api-key-form'
import { ApiKeyRedactionSection } from '../api-key-redaction-section'

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

function Harness() {
  const form = useForm<ApiKeyFormValues>({
    defaultValues: {
      ...getApiKeyFormDefaultValues(false),
      redaction_enabled: true,
      redaction_config: DEFAULT_REDACTION_CONFIG,
    },
  })
  return (
    <FormProvider {...form}>
      <ApiKeyRedactionSection open />
    </FormProvider>
  )
}

afterEach(() => vi.restoreAllMocks())

test('groups system and personal redaction scripts', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/token/redaction/guardrails') {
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
    }
    if (url === '/api/token/redaction/hook-scripts') {
      return {
        data: {
          success: true,
          data: {
            scripts: ['system-guard', 'user:9'],
            global: ['system-guard'],
            user: [{ id: 9, name: 'My redaction', mode: 'redact' }],
          },
        },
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
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nextProvider i18n={i18n}>
        <Harness />
      </I18nextProvider>
    </QueryClientProvider>
  )

  await screen.findByRole('combobox', { name: 'Hook script for extra matches' })
  await user.click(
    screen.getByRole('combobox', { name: 'Hook script for extra matches' })
  )
  expect(await screen.findByText('System scripts')).toBeVisible()
  expect(screen.getByText('My scripts')).toBeVisible()
  expect(
    await screen.findByRole('option', { name: 'My redaction' })
  ).toBeVisible()
  expect(
    await screen.findByRole('option', { name: 'system-guard' })
  ).toBeVisible()
  expect(
    screen.getByRole('combobox', { name: 'Hook script for extra matches' })
  ).toBeVisible()
})
