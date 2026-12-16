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
import { createContext, useContext, useEffect, useState } from 'react'

type SearchContextType = {
  open: boolean
  setOpen: React.Dispatch<React.SetStateAction<boolean>>
}

const SearchContext = createContext<SearchContextType | null>(null)

type SearchProviderProps = {
  children: React.ReactNode
}

/**
 * cmdk cancels Ctrl+K from its own command input, wherever that input lives —
 * inside this provider's dialog, inside a table filter's popover, anywhere. So
 * a cancelled keypress with an editable element focused is that search field's
 * own shortcut, not another panel's claim on it. Identity comes from cmdk here,
 * never from where the element sits in the tree.
 */
function keyBelongsToFocusedSearch(event: KeyboardEvent) {
  if (!event.defaultPrevented) return true
  const active = document.activeElement
  if (!(active instanceof HTMLElement)) return false
  return (
    active.closest(
      'input, textarea, select, [contenteditable]:not([contenteditable="false"])'
    ) !== null
  )
}

export function SearchProvider({ children }: SearchProviderProps) {
  const [open, setOpen] = useState(false)

  useEffect(() => {
    const down = (e: KeyboardEvent) => {
      if (e.key !== 'k' || (!e.metaKey && !e.ctrlKey)) return
      // A panel that already answered this keypress keeps it: answering it here
      // too would open two panels from one key. The exception is a focused
      // command input, whose own cmdk cancel must not swallow the shortcut.
      if (!keyBelongsToFocusedSearch(e)) return
      e.preventDefault()
      setOpen((open) => !open)
    }
    document.addEventListener('keydown', down)
    return () => document.removeEventListener('keydown', down)
  }, [])

  return (
    <SearchContext.Provider value={{ open, setOpen }}>
      {children}
    </SearchContext.Provider>
  )
}

// eslint-disable-next-line react-refresh/only-export-components
export const useSearch = () => {
  const searchContext = useContext(SearchContext)

  if (!searchContext) {
    throw new Error('useSearch has to be used within SearchProvider')
  }

  return searchContext
}
