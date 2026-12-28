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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { fixture, mockWideScreen } from './channel-configuration-fixture'
import { ConfigurationHarness } from './channel-configuration-harness'

test('the model list summarizes redirects, counts them on the routing tab, and jumps to the mapping editor', async () => {
  fixture.channel = {
    ...fixture.channel,
    model_mapping: '{"custom-model":"upstream-model"}',
  }
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(screen.getByText('1 model(s) redirected')).toBeVisible()
  const tab = screen.getByRole('tab', { name: /Routing & Mapping/ })
  expect(tab).toHaveAccessibleName(/^Routing & Mapping\s?1 model mapping\(s\)$/)
  expect(
    within(tab).queryByRole('img', { name: 'Configured' })
  ).not.toBeInTheDocument()

  await user.click(screen.getByRole('button', { name: 'Edit mapping' }))
  expect(tab).toHaveAttribute('aria-selected', 'true')
  expect(
    screen.getByRole('combobox', { name: 'Request Model Name' })
  ).toHaveValue('custom-model')
})

test('without mappings the model list offers to set up redirects and the routing tab shows no count', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const tab = screen.getByRole('tab', { name: /Routing & Mapping/ })
  expect(tab).toHaveAccessibleName('Routing & Mapping')
  expect(screen.queryByText(/model\(s\) redirected/)).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('button', { name: 'Set up model redirects' })
  )
  expect(tab).toHaveAttribute('aria-selected', 'true')
  expect(screen.getByRole('button', { name: 'Add Mapping' })).toBeVisible()
})

test('mapping guardrail alerts link to the tab that holds the fix', async () => {
  fixture.channel = {
    ...fixture.channel,
    model_mapping: '{"alias":"custom-model"}',
  }
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const routingTab = screen.getByRole('tab', { name: /Routing & Mapping/ })
  const connectionTab = screen.getByRole('tab', {
    name: /Connection & Models/,
  })
  await user.click(screen.getByRole('button', { name: 'View mapping' }))
  expect(routingTab).toHaveAttribute('aria-selected', 'true')
  await user.click(screen.getByRole('button', { name: 'View models' }))
  expect(connectionTab).toHaveAttribute('aria-selected', 'true')
})

test('redirecting a model from the model picker publishes it, adds a mapping row, and focuses its upstream field', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Configure Models' }))
  const dialog = within(
    screen.getByRole('dialog', { name: 'Configure Models' })
  )
  await user.click(
    dialog.getByRole('button', { name: 'Redirect custom-model' })
  )
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Configure Models' })
    ).not.toBeInTheDocument()
  )
  expect(
    screen.getByRole('tab', { name: /Routing & Mapping/ })
  ).toHaveAttribute('aria-selected', 'true')
  expect(
    screen.getByRole('combobox', { name: 'Request Model Name' })
  ).toHaveValue('custom-model')
  await waitFor(() =>
    expect(
      screen.getByRole('combobox', { name: 'Upstream Model Name' })
    ).toHaveFocus()
  )
})

test('fetched upstream models can be redirected in bulk with the model list synced', async () => {
  fixture.channel.models = 'custom-model,upstream-model'
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await user.click(
    await screen.findByRole('tab', { name: 'Existing Models (1)' })
  )
  await screen.findByRole('checkbox', { name: 'upstream-model' })

  await user.click(screen.getByRole('button', { name: 'Batch redirect' }))
  const dialog = within(
    screen.getByRole('dialog', { name: 'Batch add mappings' })
  )
  expect(
    dialog.getByRole('tab', { name: /Upstream model list/ })
  ).toHaveAttribute('aria-selected', 'true')
  expect(
    dialog.getByRole('checkbox', { name: 'upstream-model' })
  ).not.toBeChecked()
  await user.click(dialog.getByRole('checkbox', { name: 'upstream-model' }))
  await user.type(dialog.getByRole('textbox', { name: 'Suffix' }), '-model')
  await user.click(dialog.getByRole('button', { name: 'Add 1 mapping(s)' }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Batch add mappings' })
    ).not.toBeInTheDocument()
  )

  expect(screen.getByText('1 model(s) redirected')).toBeVisible()
  expect(screen.getByRole('button', { name: 'upstream' })).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'upstream-model' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(
    screen.getByRole('combobox', { name: 'Request Model Name' })
  ).toHaveValue('upstream')
  expect(
    screen.getByRole('combobox', { name: 'Upstream Model Name' })
  ).toHaveValue('upstream-model')
})

test('a fetched upstream model can be given a request name from its own row', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await screen.findByRole('checkbox', { name: 'upstream-model' })

  await user.click(
    screen.getByRole('button', { name: 'Redirect upstream-model' })
  )
  expect(
    screen.getByRole('tab', { name: /Routing & Mapping/ })
  ).toHaveAttribute('aria-selected', 'true')
  await waitFor(() =>
    expect(
      screen.getByRole('combobox', { name: 'Request Model Name' })
    ).toHaveFocus()
  )
  expect(
    screen.getByRole('combobox', { name: 'Upstream Model Name' })
  ).toHaveValue('upstream-model')
})

test('on wide screens redirecting a fetched model opens the floating panel beside the drawer and syncs the model list as the alias is typed', async () => {
  mockWideScreen()
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await screen.findByRole('checkbox', { name: 'upstream-model' })

  await user.click(
    screen.getByRole('button', { name: 'Redirect upstream-model' })
  )
  const panelElement = await screen.findByRole('complementary', {
    name: 'Model redirects',
  })
  const panel = within(panelElement)
  expect(panelElement).toHaveStyle({
    position: 'fixed',
    left: '916px',
    top: '16px',
    width: '420px',
  })
  // The window floats; the sheet keeps its full width.
  expect(document.querySelector('[data-slot="sheet-content"]')).toHaveClass(
    'sm:max-w-7xl'
  )
  expect(
    screen.getByRole('tab', { name: /Connection & Models/ })
  ).toHaveAttribute('aria-selected', 'true')
  const request = panel.getByRole('combobox', { name: 'Request Model Name' })
  await waitFor(() => expect(request).toHaveFocus())
  expect(
    panel.getByRole('combobox', { name: 'Upstream Model Name' })
  ).toHaveValue('upstream-model')

  await user.type(request, 'upstream')
  const picker = within(screen.getByRole('group', { name: 'Models' }))
  expect(
    picker.queryByRole('button', { name: 'upstream' })
  ).not.toBeInTheDocument()
  await user.keyboard('{Enter}')
  expect(screen.getByLabelText('Published as upstream')).toBeVisible()
  expect(picker.getByRole('button', { name: 'upstream' })).toBeVisible()
  expect(picker.getByRole('button', { name: 'custom-model' })).toBeVisible()
  expect(picker.queryByRole('button', { name: 'ups' })).not.toBeInTheDocument()

  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(
    screen.getByText('Model mappings are being edited in the floating panel.')
  ).toBeVisible()
  await user.click(
    screen.getByRole('button', { name: 'Close the panel to edit here' })
  )
  expect(
    screen.queryByRole('complementary', { name: 'Model redirects' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('combobox', { name: 'Request Model Name' })
  ).toHaveValue('upstream')
})

test('syncing another mapping in the floating editor does not re-enable search', async () => {
  mockWideScreen()
  fixture.channel.type = 43
  fixture.channel.models = 'custom-model,tools-search'
  fixture.channel.model_mapping = '{"tools-search":"search-upstream"}'
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const toggle = screen.getByRole('switch', {
    name: 'Enable search middleware',
  })
  await user.click(toggle)
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await screen.findByRole('checkbox', { name: 'upstream-model' })

  await user.click(
    screen.getByRole('button', { name: 'Redirect upstream-model' })
  )
  const panel = within(
    await screen.findByRole('complementary', { name: 'Model redirects' })
  )
  const request = panel.getAllByRole('combobox', {
    name: 'Request Model Name',
  })[1]
  await waitFor(() => expect(request).toHaveFocus())
  await user.type(request, 'another-alias')
  await user.keyboard('{Enter}')

  expect(screen.getByRole('button', { name: 'another-alias' })).toBeVisible()
  expect(toggle).not.toBeChecked()
})

test.each(['current session', 'saved preference'])(
  'quick redirect expands a panel collapsed in the %s and focuses the new request name',
  async (collapsedIn) => {
    mockWideScreen()
    fixture.channel.model_mapping = '{"existing-alias":"existing-upstream"}'
    if (collapsedIn === 'saved preference') {
      window.localStorage.setItem(
        'floating-window:channel-model-redirects',
        JSON.stringify({
          x: 1000,
          y: 80,
          width: 380,
          height: 360,
          collapsed: true,
        })
      )
    }
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={fixture.channel} />)
    await screen.findByDisplayValue('Existing channel')
    await user.click(
      screen.getByRole('button', { name: 'Fetch from Upstream' })
    )
    await screen.findByRole('checkbox', { name: 'upstream-model' })
    if (collapsedIn === 'current session') {
      await user.click(screen.getByRole('button', { name: 'Redirect panel' }))
      await user.click(screen.getByRole('button', { name: 'Collapse panel' }))
      expect(screen.getByRole('button', { name: 'Expand panel' })).toBeVisible()
    }

    await user.click(
      screen.getByRole('button', { name: 'Redirect upstream-model' })
    )
    let panelElement = await screen.findByRole('complementary', {
      name: 'Model redirects',
    })
    let panel = within(panelElement)
    await waitFor(() =>
      expect(panel.getByDisplayValue('upstream-model')).toBeVisible()
    )
    const request = panel.getAllByRole('combobox', {
      name: 'Request Model Name',
    })[1]
    await waitFor(() => expect(request).toHaveFocus())
    expect(request).toHaveValue('')
    expect(panel.getByDisplayValue('existing-alias')).toBeVisible()
    expect(panel.getByDisplayValue('existing-upstream')).toBeVisible()
    expect(screen.getByText('1 model(s) redirected')).toBeVisible()
    if (collapsedIn === 'saved preference') {
      expect(panelElement).toHaveStyle({
        left: '1000px',
        top: '80px',
        width: '380px',
        height: '360px',
      })
    }

    // Handling the draft must not prevent collapse or swallow the next shortcut for the same model.
    await user.click(panel.getByRole('button', { name: 'Collapse panel' }))
    expect(
      screen.queryByRole('complementary', { name: 'Model redirects' })
    ).not.toBeInTheDocument()
    await user.click(
      screen.getByRole('button', { name: 'Redirect upstream-model' })
    )
    panelElement = await screen.findByRole('complementary', {
      name: 'Model redirects',
    })
    panel = within(panelElement)
    await waitFor(() =>
      expect(panel.getByDisplayValue('upstream-model')).toBeVisible()
    )
    await waitFor(() =>
      expect(
        panel.getAllByRole('combobox', { name: 'Request Model Name' })[1]
      ).toHaveFocus()
    )
  }
)

test('redirecting a recognized upstream name opens an empty alias draft without changing the model list', async () => {
  mockWideScreen()
  const baseGet = vi.mocked(api.get).getMockImplementation()
  vi.spyOn(api, 'get').mockImplementation(async (url, ...rest) => {
    if (url === '/api/channel/fetch_models/42') {
      return { data: { success: true, data: ['gpt-4o-all'] } }
    }
    if (url === '/api/channel/models') {
      return { data: { success: true, data: [{ id: 'gpt-4o' }] } }
    }
    return baseGet?.(url, ...rest)
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await user.click(
    await screen.findByRole('button', { name: 'Redirect gpt-4o-all' })
  )
  const panel = within(
    await screen.findByRole('complementary', { name: 'Model redirects' })
  )
  const request = panel.getByRole('combobox', { name: 'Request Model Name' })
  await waitFor(() => expect(request).toHaveFocus())
  expect(request).toHaveValue('')
  expect(
    panel.getByRole('combobox', { name: 'Upstream Model Name' })
  ).toHaveValue('gpt-4o-all')
  expect(screen.queryByLabelText('Published as gpt-4o')).not.toBeInTheDocument()
  expect(
    within(screen.getByRole('group', { name: 'Models' })).getByRole('button', {
      name: 'custom-model',
    })
  ).toBeVisible()
  expect(screen.queryByText('1 model(s) redirected')).not.toBeInTheDocument()
})

test('the redirect panel batch action starts empty and only applies explicitly selected models after preview', async () => {
  mockWideScreen()
  fixture.channel.models = 'custom-model,gpt-4o-all,o3-all'
  const baseGet = vi.mocked(api.get).getMockImplementation()
  vi.spyOn(api, 'get').mockImplementation(async (url, ...rest) => {
    if (url === '/api/channel/fetch_models/42') {
      return { data: { success: true, data: ['gpt-4o-all', 'o3-all'] } }
    }
    if (url === '/api/channel/models') {
      return { data: { success: true, data: [{ id: 'gpt-4o' }] } }
    }
    return baseGet?.(url, ...rest)
  })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  await user.click(
    await screen.findByRole('tab', { name: 'Existing Models (2)' })
  )
  await screen.findByRole('checkbox', { name: 'gpt-4o-all' })

  await user.click(screen.getByRole('button', { name: 'Redirect panel' }))
  const panel = within(
    await screen.findByRole('complementary', { name: 'Model redirects' })
  )
  expect(panel.queryByText('Suggested rules')).not.toBeInTheDocument()
  await user.click(panel.getByRole('button', { name: 'Batch Add' }))
  let dialog = within(
    screen.getByRole('dialog', { name: 'Batch add mappings' })
  )
  expect(dialog.getByRole('checkbox', { name: 'gpt-4o-all' })).not.toBeChecked()
  expect(dialog.getByRole('checkbox', { name: 'o3-all' })).not.toBeChecked()
  await user.click(dialog.getByRole('checkbox', { name: 'gpt-4o-all' }))
  await user.type(dialog.getByRole('textbox', { name: 'Suffix' }), '-all')
  await user.click(dialog.getByRole('button', { name: 'Cancel' }))
  const picker = within(screen.getByRole('group', { name: 'Models' }))
  expect(picker.getByRole('button', { name: 'gpt-4o-all' })).toBeVisible()
  expect(
    picker.queryByRole('button', { name: 'gpt-4o' })
  ).not.toBeInTheDocument()

  await user.click(panel.getByRole('button', { name: 'Batch Add' }))
  dialog = within(screen.getByRole('dialog', { name: 'Batch add mappings' }))
  expect(dialog.getByRole('checkbox', { name: 'gpt-4o-all' })).not.toBeChecked()
  await user.click(dialog.getByRole('checkbox', { name: 'gpt-4o-all' }))
  await user.type(dialog.getByRole('textbox', { name: 'Suffix' }), '-all')
  expect(dialog.getByRole('list', { name: 'Preview' })).toHaveTextContent(
    'gpt-4ogpt-4o-all'
  )
  await user.click(dialog.getByRole('button', { name: 'Add 1 mapping(s)' }))
  expect(
    panel.getAllByRole('combobox', { name: 'Request Model Name' })
  ).toHaveLength(1)
  expect(picker.getByRole('button', { name: 'gpt-4o' })).toBeVisible()
  expect(picker.getByRole('button', { name: 'o3-all' })).toBeVisible()
  expect(picker.queryByRole('button', { name: 'o3' })).not.toBeInTheDocument()
  expect(screen.getByText('1 model(s) redirected')).toBeVisible()

  await user.click(panel.getByRole('button', { name: 'Collapse panel' }))
  expect(
    screen.queryByRole('complementary', { name: 'Model redirects' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Expand panel' }))
  expect(
    screen.getByRole('complementary', { name: 'Model redirects' })
  ).toBeVisible()
})
