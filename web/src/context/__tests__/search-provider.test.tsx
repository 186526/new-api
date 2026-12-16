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
import { useEffect } from 'react'
import { describe, expect, it } from 'vitest'

import { SearchProvider, useSearch } from '@/context/search-provider'

function SearchState() {
  const { open } = useSearch()
  return (
    <output aria-label='Dashboard search'>{open ? 'open' : 'closed'}</output>
  )
}

/**
 * Answers Cmd/Ctrl+K before the provider does. A child's effect runs before its
 * parent's, which is the order the docs palette registers in, so this stands in
 * for a panel that took the keypress first.
 */
function ClaimShortcut() {
  useEffect(() => {
    const claim = (event: KeyboardEvent) => {
      if (event.key === 'k' && (event.metaKey || event.ctrlKey)) {
        event.preventDefault()
      }
    }
    document.addEventListener('keydown', claim)
    return () => document.removeEventListener('keydown', claim)
  }, [])
  return null
}

describe('SearchProvider shortcut', () => {
  it('opens with Cmd+K and closes with it again when nothing else answers', async () => {
    const user = userEvent.setup()
    render(
      <SearchProvider>
        <SearchState />
      </SearchProvider>
    )
    const state = screen.getByLabelText('Dashboard search')
    expect(state).toHaveTextContent('closed')

    await user.keyboard('{Meta>}k{/Meta}')
    expect(state).toHaveTextContent('open')

    await user.keyboard('{Meta>}k{/Meta}')
    expect(state).toHaveTextContent('closed')
  })

  it('answers Ctrl+K as well, so the shortcut works off macOS', async () => {
    const user = userEvent.setup()
    render(
      <SearchProvider>
        <SearchState />
      </SearchProvider>
    )

    await user.keyboard('{Control>}k{/Control}')

    expect(screen.getByLabelText('Dashboard search')).toHaveTextContent('open')
  })

  it('stays closed when a handler registered first already took the keypress', async () => {
    const user = userEvent.setup()
    render(
      <SearchProvider>
        <ClaimShortcut />
        <SearchState />
      </SearchProvider>
    )

    await user.keyboard('{Meta>}k{/Meta}')

    // One keypress must not open two panels: the panel that answered first
    // keeps it, and the dashboard search leaves it alone.
    expect(screen.getByLabelText('Dashboard search')).toHaveTextContent(
      'closed'
    )
  })
})
