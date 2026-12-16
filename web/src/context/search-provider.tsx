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
 * cmdk cancels Ctrl+K from inside its own root (its vim bindings), whichever of
 * its elements holds focus — the input, or the list it focuses on click. That
 * cancel belongs to a filter widget, not to a search panel answering the key.
 */
function cancelsFromCommandWidget(event: KeyboardEvent) {
  return (
    event.target instanceof Element &&
    event.target.closest('[cmdk-root]') !== null
  )
}

export function SearchProvider({ children }: SearchProviderProps) {
  const [open, setOpen] = useState(false)

  useEffect(() => {
    // This provider only ever opens its panel, and only while the panel is
    // closed: in that state none of the panel's elements hold focus, so a
    // command widget's cancel cannot arise on this path. The open panel closes
    // itself from a listener of its own, which this one never competes with.
    if (open) return
    const down = (e: KeyboardEvent) => {
      // Caps Lock reports the letter as typed, so compare it case-folded; the
      // panel's own listener does the same.
      if (e.key.toLowerCase() !== 'k') return
      if (!e.metaKey && !e.ctrlKey) return
      // A search panel that was registered earlier already answered this
      // keypress and opened its own panel: opening this one too would put two
      // panels on screen from one key. A command widget's own cancel is not
      // such an answer, so it does not stop us.
      if (e.defaultPrevented && !cancelsFromCommandWidget(e)) return
      e.preventDefault()
      setOpen(true)
    }
    document.addEventListener('keydown', down)
    return () => document.removeEventListener('keydown', down)
  }, [open])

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
