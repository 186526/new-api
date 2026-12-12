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
// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { PlaygroundGroupSelect } from '../playground-group-select'

const groupsResponse = {
  data: {
    success: true,
    data: {
      trial: { desc: 'Trial tier', ratio: 1 },
      standard: { desc: 'Standard tier', ratio: 1.2 },
    },
  },
}

function show(
  props: Partial<Parameters<typeof PlaygroundGroupSelect>[0]> = {}
) {
  const onChange = vi.fn()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  render(
    <QueryClientProvider client={client}>
      <PlaygroundGroupSelect value='' onChange={onChange} {...props} />
    </QueryClientProvider>
  )
  return { onChange }
}

describe('PlaygroundGroupSelect', () => {
  it('lists the caller groups under the accessible label', async () => {
    vi.spyOn(api, 'get').mockResolvedValue(groupsResponse)
    show()

    expect(screen.getByLabelText('Group')).toBeInTheDocument()
    expect(
      await screen.findByRole('option', { name: 'trial' })
    ).toBeInTheDocument()
    expect(screen.getByRole('option', { name: 'standard' })).toBeInTheDocument()
  })

  it('reports the selected group when another one is picked', async () => {
    vi.spyOn(api, 'get').mockResolvedValue(groupsResponse)
    const user = userEvent.setup()
    const { onChange } = show({ value: 'trial' })

    await screen.findByRole('option', { name: 'standard' })
    await user.selectOptions(screen.getByLabelText('Group'), 'standard')

    expect(onChange).toHaveBeenCalledWith('standard')
  })

  it('offers an empty option only when all groups are allowed', async () => {
    vi.spyOn(api, 'get').mockResolvedValue(groupsResponse)
    const locked = show()
    await screen.findByRole('option', { name: 'trial' })
    expect(screen.queryByRole('option', { name: 'All groups' })).toBeNull()
    locked.onChange.mockReset()

    render(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { gcTime: 0 } } })}
      >
        <PlaygroundGroupSelect value='trial' onChange={vi.fn()} allGroups />
      </QueryClientProvider>
    )
    expect(
      await screen.findAllByRole('option', { name: 'All groups' })
    ).not.toHaveLength(0)
  })

  it('shows the loading state until the groups arrive', async () => {
    vi.spyOn(api, 'get').mockReturnValue(new Promise(() => {}))
    show()

    expect(screen.getByText('Loading groups...')).toBeInTheDocument()
  })

  it('shows the failure and retries without a toast', async () => {
    const failing = vi
      .spyOn(api, 'get')
      .mockRejectedValueOnce(new Error('network down'))
      .mockResolvedValue(groupsResponse)
    const user = userEvent.setup()
    show()

    expect(await screen.findByText('Failed to load groups')).toBeInTheDocument()
    expect(screen.getByLabelText('Group')).not.toBeDisabled()

    await user.click(screen.getByRole('button', { name: 'Retry' }))

    expect(failing).toHaveBeenCalledTimes(2)
    expect(
      await screen.findByRole('option', { name: 'trial' })
    ).toBeInTheDocument()
    expect(screen.queryByText('Failed to load groups')).toBeNull()
  })

  it('keeps a group that the server list no longer contains', async () => {
    vi.spyOn(api, 'get').mockResolvedValue(groupsResponse)
    show({ value: 'legacy' })

    expect(
      await screen.findByRole('option', { name: 'legacy' })
    ).toBeInTheDocument()
  })
})
