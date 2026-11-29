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
import { MistralBillingLedgerSetting } from '../mistral-billing-ledger-setting'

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
        <MistralBillingLedgerSetting channelType={props.channelType} />
        <button type='submit'>Save</button>
      </form>
    </Form>
  )
}

describe('Mistral billing allowance setting', () => {
  test('Mistral channels show the selector and default to auto', () => {
    render(<SettingsForm channelType={CHANNEL_TYPE_MISTRAL} onSave={vi.fn()} />)

    expect(
      screen.getByRole('combobox', { name: 'Billing allowance' })
    ).toHaveTextContent('Auto')
  })

  test('non-Mistral channels hide the selector and omit the setting', async () => {
    const user = userEvent.setup()
    const saved: ChannelFormValues[] = []
    render(
      <SettingsForm channelType={14} onSave={(values) => saved.push(values)} />
    )

    expect(
      screen.queryByRole('combobox', { name: 'Billing allowance' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(JSON.parse(buildSettingJSON(saved[0]))).not.toHaveProperty(
      'mistral_billing_ledger'
    )
  })

  test('choosing the API allowance marks it and writes both stored keys', async () => {
    const user = userEvent.setup()
    const saved: ChannelFormValues[] = []
    render(
      <SettingsForm
        channelType={CHANNEL_TYPE_MISTRAL}
        onSave={(values) => saved.push(values)}
      />
    )

    await user.click(
      screen.getByRole('combobox', { name: 'Billing allowance' })
    )
    await user.click(screen.getByRole('option', { name: 'API allowance' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(saved[0].mistral_billing_ledger).toBe('api')
    expect(JSON.parse(buildSettingJSON(saved[0]))).toMatchObject({
      mistral_billing_ledger: 'api',
      mistral_vibe_attribution: false,
    })
  })
})
