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
import { expect, test } from 'vitest'

import { channelSchema } from '../../types'
import {
  buildSettingJSON,
  CHANNEL_FORM_DEFAULT_VALUES,
  readMistralBillingLedger,
  transformChannelToFormDefaults,
  transformFormDataToUpdatePayload,
  type ChannelFormValues,
} from '../channel-form'

const CHANNEL_TYPE_MISTRAL = 42

function createMistralChannel(setting: Record<string, unknown>) {
  return channelSchema.parse({
    id: 1,
    name: 'Mistral plan',
    key: '',
    type: CHANNEL_TYPE_MISTRAL,
    status: 1,
    created_time: 0,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    setting: JSON.stringify(setting),
  })
}

function formValues(overrides: Partial<ChannelFormValues>): ChannelFormValues {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Mistral plan',
    type: CHANNEL_TYPE_MISTRAL,
    models: 'mistral-large-latest',
    ...overrides,
  }
}

test('a channel saved with the older switch off reads as the API allowance', () => {
  const channel = createMistralChannel({ mistral_vibe_attribution: false })

  expect(transformChannelToFormDefaults(channel).mistral_billing_ledger).toBe(
    'api'
  )
})

test('a channel saved with the older switch on reads as auto', () => {
  const channel = createMistralChannel({ mistral_vibe_attribution: true })

  expect(transformChannelToFormDefaults(channel).mistral_billing_ledger).toBe(
    'auto'
  )
})

test('the stored ledger wins over the older switch', () => {
  const channel = createMistralChannel({
    mistral_billing_ledger: 'vibe',
    mistral_vibe_attribution: false,
  })

  expect(transformChannelToFormDefaults(channel).mistral_billing_ledger).toBe(
    'vibe'
  )
})

test('an unknown stored ledger falls back to the older switch', () => {
  expect(readMistralBillingLedger('unexpected', false)).toBe('api')
  expect(readMistralBillingLedger('unexpected', undefined)).toBe('auto')
})

test.each(['auto', 'vibe', 'api'] as const)(
  'a Mistral channel writes the %s ledger and the matching older switch',
  (ledger) => {
    const setting = JSON.parse(
      buildSettingJSON(formValues({ mistral_billing_ledger: ledger }))
    )

    expect(setting.mistral_billing_ledger).toBe(ledger)
    expect(setting.mistral_vibe_attribution).toBe(ledger !== 'api')
  }
)

test('a channel of another type stores neither ledger key', () => {
  const setting = JSON.parse(
    buildSettingJSON(formValues({ type: 14, mistral_billing_ledger: 'vibe' }))
  )

  expect(setting).not.toHaveProperty('mistral_billing_ledger')
  expect(setting).not.toHaveProperty('mistral_vibe_attribution')
})

test('saving another channel type drops both ledger keys from the settings column', () => {
  const values = formValues({
    type: 14,
    mistral_billing_ledger: 'vibe',
    settings: JSON.stringify({
      mistral_billing_ledger: 'vibe',
      mistral_vibe_attribution: false,
    }),
  })

  const payload = transformFormDataToUpdatePayload(values, 1)
  const settings = JSON.parse(String(payload.settings))
  expect(settings).not.toHaveProperty('mistral_billing_ledger')
  expect(settings).not.toHaveProperty('mistral_vibe_attribution')
})

test('saving an older API-only channel keeps it on the API allowance', () => {
  const channel = createMistralChannel({ mistral_vibe_attribution: false })
  const values = transformChannelToFormDefaults(channel)

  const payload = transformFormDataToUpdatePayload(values, channel.id)
  expect(JSON.parse(String(payload.setting))).toMatchObject({
    mistral_billing_ledger: 'api',
    mistral_vibe_attribution: false,
  })
})
