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
import { describe, expect, test, vi } from 'vitest'

import { Form } from '@/components/ui/form'

import { CHANNEL_TYPE_MISTRAL } from '../../constants'
import {
  buildSettingJSON,
  CHANNEL_FORM_DEFAULT_VALUES,
  type ChannelFormValues,
} from '../../lib/channel-form'
import { MistralAffinityModeSetting } from '../mistral-affinity-mode-setting'

function SettingsForm(props: {
  channelType: number
  defaultValues?: Partial<ChannelFormValues>
  onSave: (values: ChannelFormValues) => void
}) {
  const form = useForm<ChannelFormValues>({
    defaultValues: {
      ...CHANNEL_FORM_DEFAULT_VALUES,
      ...props.defaultValues,
      type: props.channelType,
    },
  })

  return (
    <Form {...form}>
      <form onSubmit={form.handleSubmit(props.onSave)}>
        <MistralAffinityModeSetting channelType={props.channelType} />
        <button type='submit'>Save</button>
      </form>
    </Form>
  )
}

describe('Mistral affinity mode setting', () => {
  test('Mistral channels show the selector and default to the session route', () => {
    render(<SettingsForm channelType={CHANNEL_TYPE_MISTRAL} onSave={vi.fn()} />)

    expect(
      screen.getByRole('combobox', { name: 'Affinity routing' })
    ).toHaveTextContent('Session')
  })

  test('non-Mistral channels hide the selector and omit the setting', async () => {
    const user = userEvent.setup()
    const saved: ChannelFormValues[] = []
    render(
      <SettingsForm channelType={14} onSave={(values) => saved.push(values)} />
    )

    expect(
      screen.queryByRole('combobox', { name: 'Affinity routing' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(JSON.parse(buildSettingJSON(saved[0]))).not.toHaveProperty(
      'mistral_affinity_mode'
    )
  })

  test('choosing the session route writes it to the setting', async () => {
    const user = userEvent.setup()
    const saved: ChannelFormValues[] = []
    render(
      <SettingsForm
        channelType={CHANNEL_TYPE_MISTRAL}
        defaultValues={{ mistral_affinity_mode: 'token' }}
        onSave={(values) => saved.push(values)}
      />
    )

    await user.click(screen.getByRole('combobox', { name: 'Affinity routing' }))
    await user.click(screen.getByRole('option', { name: 'Session' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(saved[0].mistral_affinity_mode).toBe('session')
    expect(JSON.parse(buildSettingJSON(saved[0]))).toMatchObject({
      mistral_affinity_mode: 'session',
    })
  })

  test('choosing the token route writes it explicitly to the setting', async () => {
    const user = userEvent.setup()
    const saved: ChannelFormValues[] = []
    render(
      <SettingsForm
        channelType={CHANNEL_TYPE_MISTRAL}
        defaultValues={{ mistral_affinity_mode: 'session' }}
        onSave={(values) => saved.push(values)}
      />
    )

    await user.click(screen.getByRole('combobox', { name: 'Affinity routing' }))
    await user.click(screen.getByRole('option', { name: 'Token' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(saved[0].mistral_affinity_mode).toBe('token')
    expect(JSON.parse(buildSettingJSON(saved[0]))).toMatchObject({
      mistral_affinity_mode: 'token',
    })
  })
})
