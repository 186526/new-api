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
  readMistralAffinityMode,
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

test('a stored session route reads back as session', () => {
  const channel = createMistralChannel({ mistral_affinity_mode: 'session' })

  expect(transformChannelToFormDefaults(channel).mistral_affinity_mode).toBe(
    'session'
  )
})

test('an absent, empty or unknown stored route reads as unset', () => {
  expect(readMistralAffinityMode(undefined)).toBeUndefined()
  expect(readMistralAffinityMode('')).toBeUndefined()
  expect(readMistralAffinityMode('unexpected')).toBeUndefined()
})

test('an absent stored route opens on the session default', () => {
  const channel = createMistralChannel({})

  expect(transformChannelToFormDefaults(channel).mistral_affinity_mode).toBe(
    'session'
  )
})

test('a stored token route reads back as token', () => {
  const channel = createMistralChannel({ mistral_affinity_mode: 'token' })

  expect(transformChannelToFormDefaults(channel).mistral_affinity_mode).toBe(
    'token'
  )
})

test.each(['token', 'session'] as const)(
  'a Mistral channel writes the %s route',
  (mode) => {
    const setting = JSON.parse(
      buildSettingJSON(formValues({ mistral_affinity_mode: mode }))
    )

    expect(setting.mistral_affinity_mode).toBe(mode)
  }
)

test('a Mistral channel with no chosen route writes the session default', () => {
  const setting = JSON.parse(
    buildSettingJSON(formValues({ mistral_affinity_mode: undefined }))
  )

  expect(setting.mistral_affinity_mode).toBe('session')
})

test('a channel of another type stores no affinity route', () => {
  const setting = JSON.parse(
    buildSettingJSON(formValues({ type: 14, mistral_affinity_mode: 'session' }))
  )

  expect(setting).not.toHaveProperty('mistral_affinity_mode')
})

test('an untouched channel keeps the session route through edit and save', () => {
  const channel = createMistralChannel({})

  const values = transformChannelToFormDefaults(channel)
  const payload = transformFormDataToUpdatePayload(values, channel.id)

  expect(JSON.parse(String(payload.setting))).toMatchObject({
    mistral_affinity_mode: 'session',
  })
})
