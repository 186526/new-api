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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, expect, it } from 'vitest'

import {
  Dialog as DialogRoot,
  DialogContent,
  DialogTitle,
} from '@/components/ui/dialog'
import { Sheet, SheetContent, SheetTitle } from '@/components/ui/sheet'

import { SearchBar, type SearchBarProps } from '../search-bar'

const PLACEHOLDER = 'Search model name, provider, endpoint, or tag...'

/** The pricing page's search field, driven by the real component. */
function renderSearchBar(props: Partial<SearchBarProps> = {}) {
  function Harness() {
    const [value, setValue] = useState('')
    return (
      <SearchBar
        value={value}
        onChange={setValue}
        onClear={() => setValue('')}
        placeholder={PLACEHOLDER}
        {...props}
      />
    )
  }
  render(<Harness />)
  return screen.getByRole('textbox', { name: PLACEHOLDER })
}

describe('SearchBar shortcut', () => {
  it('focuses the field when the shortcut is typed under Caps Lock', async () => {
    const user = userEvent.setup()
    const field = renderSearchBar()

    // Caps Lock reports the letter as typed, so the key arrives as "K".
    await user.keyboard('{Control>}K{/Control}')

    expect(field).toHaveFocus()
  })

  it('focuses the field on Meta+K as well, so the shortcut works on macOS', async () => {
    const user = userEvent.setup()
    const field = renderSearchBar()

    await user.keyboard('{Meta>}k{/Meta}')

    expect(field).toHaveFocus()
  })

  it('leaves the keypress to a textarea that has focus', async () => {
    const user = userEvent.setup()
    render(
      <>
        <textarea aria-label='Prompt' />
        <SearchBar
          value=''
          onChange={() => undefined}
          onClear={() => undefined}
        />
      </>
    )
    const textarea = screen.getByRole('textbox', { name: 'Prompt' })
    const field = screen.getByRole('textbox', { name: 'Search models...' })
    textarea.focus()

    await user.keyboard('{Control>}k{/Control}')

    expect(textarea).toHaveFocus()
    expect(field).not.toHaveFocus()
  })

  it('stays out of the way while the model details sheet is open', async () => {
    const user = userEvent.setup()
    render(
      <>
        <Sheet open onOpenChange={() => undefined}>
          <SheetContent>
            <SheetTitle>Model details</SheetTitle>
          </SheetContent>
        </Sheet>
        <SearchBar
          value=''
          onChange={() => undefined}
          onClear={() => undefined}
        />
      </>
    )
    const sheet = await screen.findByRole('dialog', { name: 'Model details' })
    expect(sheet).toHaveAttribute('data-slot', 'sheet-content')
    // The open panel marks the page behind it inert, so the field is off the
    // accessibility tree; it is still the element the shortcut must not focus.
    const field = screen.getByRole('textbox', {
      name: 'Search models...',
      hidden: true,
    })

    await user.keyboard('{Control>}k{/Control}')

    expect(field).not.toHaveFocus()
  })

  it('stays out of the way while a dialog is open', async () => {
    const user = userEvent.setup()
    render(
      <>
        <DialogRoot open onOpenChange={() => undefined}>
          <DialogContent>
            <DialogTitle>Sign in to continue</DialogTitle>
          </DialogContent>
        </DialogRoot>
        <SearchBar
          value=''
          onChange={() => undefined}
          onClear={() => undefined}
        />
      </>
    )
    await screen.findByRole('dialog', { name: 'Sign in to continue' })
    const field = screen.getByRole('textbox', {
      name: 'Search models...',
      hidden: true,
    })

    await user.keyboard('{Control>}k{/Control}')

    expect(field).not.toHaveFocus()
  })

  it('keeps the key from a handler that already answered it', async () => {
    const claim = (event: KeyboardEvent) => event.preventDefault()
    document.addEventListener('keydown', claim)
    try {
      const user = userEvent.setup()
      const field = renderSearchBar()

      await user.keyboard('{Control>}k{/Control}')

      expect(field).not.toHaveFocus()
    } finally {
      document.removeEventListener('keydown', claim)
    }
  })

  it('blurs the field when Escape is typed inside it', async () => {
    const user = userEvent.setup()
    const field = renderSearchBar()
    field.focus()
    expect(field).toHaveFocus()

    await user.keyboard('{Escape}')

    await waitFor(() => expect(field).not.toHaveFocus())
  })

  it('names the field with the text it shows as a placeholder', () => {
    render(
      <SearchBar
        value=''
        onChange={() => undefined}
        onClear={() => undefined}
      />
    )

    const field = screen.getByRole('textbox', { name: 'Search models...' })
    expect(field).toHaveAttribute('placeholder', 'Search models...')
  })
})
