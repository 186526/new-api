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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useForm } from 'react-hook-form'
import { describe, expect, test } from 'vitest'

import { Form } from '@/components/ui/form'

import {
  CHANNEL_TYPE_MISTRAL,
  CHANNEL_TYPE_SGLANG,
  CHANNEL_TYPE_VLLM,
} from '../../constants'
import { CHANNEL_TYPE_ADVANCED_CUSTOM } from '../../lib/advanced-custom'
import {
  buildSettingJSON,
  CHANNEL_FORM_DEFAULT_VALUES,
  transformChannelToFormDefaults,
  type ChannelFormValues,
} from '../../lib/channel-form'
import { channelSchema } from '../../types'
import { ResponsesCompactionSetting } from '../responses-compaction-setting'

const supportedChannelTypes = [
  8,
  CHANNEL_TYPE_MISTRAL,
  CHANNEL_TYPE_ADVANCED_CUSTOM,
  CHANNEL_TYPE_VLLM,
  CHANNEL_TYPE_SGLANG,
]

function SettingsForm(props: {
  channelType: number
  disabled?: boolean
  onSave: (values: ChannelFormValues) => void
}) {
  const form = useForm<ChannelFormValues>({
    defaultValues: {
      ...CHANNEL_FORM_DEFAULT_VALUES,
      type: props.channelType,
    },
  })
  return (
    <Form {...form}>
      <form onSubmit={form.handleSubmit(props.onSave)}>
        <ResponsesCompactionSetting
          channelType={props.channelType}
          disabled={props.disabled}
        />
        <button type='submit'>Save</button>
      </form>
    </Form>
  )
}

describe('Responses compaction channel setting', () => {
  test.each(supportedChannelTypes)(
    'channel type %s shows the selector with the native default',
    (channelType) => {
      render(
        <SettingsForm channelType={channelType} onSave={() => undefined} />
      )
      expect(
        screen.getByRole('combobox', { name: 'Responses compaction' })
      ).toHaveTextContent('Channel endpoint')
    }
  )

  test('an unsupported channel hides the selector and never writes the chat mode', async () => {
    const user = userEvent.setup()
    const saved: ChannelFormValues[] = []
    render(
      <SettingsForm channelType={1} onSave={(values) => saved.push(values)} />
    )

    expect(
      screen.queryByRole('combobox', { name: 'Responses compaction' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(JSON.parse(buildSettingJSON(saved[0]))).not.toHaveProperty(
      'responses_compaction'
    )
  })

  test('choosing the chat summary writes it to the setting JSON', async () => {
    const user = userEvent.setup()
    const saved: ChannelFormValues[] = []
    render(
      <SettingsForm
        channelType={CHANNEL_TYPE_MISTRAL}
        onSave={(values) => saved.push(values)}
      />
    )

    await user.click(
      screen.getByRole('combobox', { name: 'Responses compaction' })
    )
    await user.click(screen.getByRole('option', { name: 'Chat summary' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(saved[0].responses_compaction).toBe('chat')
    expect(JSON.parse(buildSettingJSON(saved[0])).responses_compaction).toBe(
      'chat'
    )
  })

  test('the native default is not written, so a saved channel keeps its JSON', async () => {
    const user = userEvent.setup()
    const saved: ChannelFormValues[] = []
    render(
      <SettingsForm
        channelType={CHANNEL_TYPE_MISTRAL}
        onSave={(values) => saved.push(values)}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(JSON.parse(buildSettingJSON(saved[0]))).not.toHaveProperty(
      'responses_compaction'
    )
  })

  test('a saved chat mode is read back into the form', () => {
    const channel = channelSchema.parse({
      id: 1,
      name: 'Mistral channel',
      key: '',
      type: CHANNEL_TYPE_MISTRAL,
      status: 1,
      created_time: 0,
      test_time: 0,
      response_time: 0,
      balance_updated_time: 0,
      setting: JSON.stringify({ responses_compaction: 'chat' }),
    })

    expect(transformChannelToFormDefaults(channel).responses_compaction).toBe(
      'chat'
    )
  })

  test('locked channel settings prevent changing the mode', () => {
    render(
      <SettingsForm
        channelType={CHANNEL_TYPE_MISTRAL}
        disabled
        onSave={() => undefined}
      />
    )

    expect(
      screen.getByRole('combobox', { name: 'Responses compaction' })
    ).toBeDisabled()
  })
})
