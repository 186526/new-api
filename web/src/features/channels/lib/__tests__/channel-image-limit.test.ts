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
  createChannelFormSchema,
  readChannelImageLimit,
  transformChannelToFormDefaults,
  transformFormDataToUpdatePayload,
  type ChannelFormValues,
} from '../channel-form'

const CHANNEL_TYPE_OPENAI = 1

function createChannel(setting: Record<string, unknown>) {
  return channelSchema.parse({
    id: 1,
    name: 'OpenAI',
    key: '',
    type: CHANNEL_TYPE_OPENAI,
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
    name: 'OpenAI',
    type: CHANNEL_TYPE_OPENAI,
    models: 'gpt-4o',
    ...overrides,
  }
}

test('a stored image limit hydrates the form field', () => {
  const channel = createChannel({ max_images_per_request: 20 })

  expect(transformChannelToFormDefaults(channel).max_images_per_request).toBe(
    20
  )
})

test('a missing or nonpositive image limit reads as no limit', () => {
  expect(readChannelImageLimit(0)).toBeUndefined()
  expect(readChannelImageLimit(-1)).toBeUndefined()
  expect(readChannelImageLimit(undefined)).toBeUndefined()
  expect(readChannelImageLimit(20)).toBe(20)
})

test('the form writes the limit into the setting JSON', () => {
  const setting = JSON.parse(
    buildSettingJSON(formValues({ max_images_per_request: 20 }))
  )

  expect(setting.max_images_per_request).toBe(20)
})

test('an empty or zero limit stores no key', () => {
  expect(
    JSON.parse(
      buildSettingJSON(formValues({ max_images_per_request: undefined }))
    )
  ).not.toHaveProperty('max_images_per_request')
  expect(
    JSON.parse(buildSettingJSON(formValues({ max_images_per_request: 0 })))
  ).not.toHaveProperty('max_images_per_request')
})

test('a saved channel keeps its stored limit through a round trip', () => {
  const channel = createChannel({ max_images_per_request: 20 })
  const values = transformChannelToFormDefaults(channel)

  const payload = transformFormDataToUpdatePayload(values, channel.id)
  expect(JSON.parse(String(payload.setting)).max_images_per_request).toBe(20)
})

test('the form rejects a negative image limit at its own field', () => {
  const result = createChannelFormSchema().safeParse(
    formValues({ max_images_per_request: -1 })
  )

  expect(result.error?.issues[0]?.path).toEqual(['max_images_per_request'])
})
