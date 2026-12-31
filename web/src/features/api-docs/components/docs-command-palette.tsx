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
import { defaultFilter } from 'cmdk'
import { SearchIcon } from 'lucide-react'
import { useEffect, useMemo, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Command,
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from '@/components/ui/command'
import { lifecycleNames } from '@/features/system-settings/hooks/lifecycle-examples'
import { isModalPanelOpen, keyLandsInTextField } from '@/lib/keyboard'

import type { ApiProtocolId } from '../constants'
import {
  buildCommandIndex,
  highlightSection,
  type DocsCommand,
  type OpenGuide,
  type SupportedEndpointMap,
} from '../lib/command-index'

type DocsCommandPaletteProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  /**
   * Opens one protocol section. The panel does not scroll by itself: the page
   * owns the protocol filter, and a section the filter hides is not mounted
   * yet, so only the page can clear the filter first and scroll once the
   * section exists.
   */
  onOpenSection: (anchor: ApiProtocolId) => void
  /** Opens one guide section, which the page scrolls to below the protocols. */
  onOpenGuide?: OpenGuide
  supportedEndpoint?: SupportedEndpointMap
}

function filterCommand(
  value: string,
  search: string,
  keywords?: string[]
): number {
  if (!value.startsWith('guide:') || !keywords?.length) {
    return defaultFilter(value, search, keywords)
  }
  // Joining unrelated lifecycle names lets a fuzzy search for "replay" match Hooks.
  return Math.max(
    ...keywords.map((keyword) => defaultFilter(value, search, [keyword]))
  )
}

function ResultItem(props: { command: DocsCommand } & { onOpen: () => void }) {
  return (
    <CommandItem
      value={props.command.id}
      keywords={props.command.keywords}
      onSelect={props.onOpen}
      className='items-start gap-2'
    >
      <SearchIcon aria-hidden='true' className='text-muted-foreground mt-0.5' />
      <span className='flex min-w-0 flex-1 flex-col'>
        <span className='min-w-0 truncate'>{props.command.label}</span>
        <span className='text-muted-foreground min-w-0 truncate font-mono text-xs'>
          {props.command.detail}
        </span>
      </span>
    </CommandItem>
  )
}

/**
 * The docs search panel: `Cmd`/`Ctrl`+`K` from the page, then a protocol name,
 * an endpoint path or a client name. The index is built in the browser from
 * `API_PROTOCOLS`, so no request is made and every protocol is findable even
 * while the filter bar shows one group.
 *
 * This is not `web/src/components/command-menu.tsx`: that panel lists dashboard
 * routes and theme switches for the sidebar's search, while this one indexes
 * the protocols, endpoints and clients of one page, puts the chosen protocol in
 * the URL hash through the page's own filter logic, and rings it for a moment.
 * Both listen for the same shortcut, so this handler only takes it when nobody
 * else did, when no text field has focus, and when no other panel is open: one
 * keypress must never toggle two panels or steal a key from a field.
 */
export function DocsCommandPalette(props: DocsCommandPaletteProps) {
  const { t } = useTranslation()
  const searchInput = useRef<HTMLInputElement>(null)
  const groups = useMemo(
    () => buildCommandIndex(t, props.supportedEndpoint),
    [t, props.supportedEndpoint]
  )

  const { onOpenChange, open } = props

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      // Caps Lock reports the letter as typed, so compare it case-folded; the
      // dashboard's search and its panel do the same.
      if (event.key.toLowerCase() !== 'k') return
      if (!event.metaKey && !event.ctrlKey) return
      if (open) {
        // Closing must come first: the palette is open, and the command input
        // cancels this key itself, so the text-field guard and the
        // defaultPrevented guard would otherwise keep the panel open.
        event.preventDefault()
        onOpenChange(false)
        return
      }
      // A handler that was registered earlier, such as the dashboard's own
      // search, already answered this keypress: answering it again would open
      // both panels from one key.
      if (event.defaultPrevented) return
      if (keyLandsInTextField(event)) return
      if (isModalPanelOpen()) return
      event.preventDefault()
      onOpenChange(true)
    }
    document.addEventListener('keydown', onKeyDown)
    return () => document.removeEventListener('keydown', onKeyDown)
  }, [onOpenChange, open])

  return (
    <CommandDialog
      open={open}
      onOpenChange={onOpenChange}
      title={t('apiDocs.palette.title', { defaultValue: 'Search the docs' })}
      description={t('apiDocs.palette.description', {
        defaultValue: 'Find a protocol, an endpoint path or a client.',
      })}
      className='sm:max-w-lg!'
    >
      <Command filter={filterCommand}>
        <CommandInput
          ref={searchInput}
          placeholder={t('apiDocs.palette.placeholder', {
            defaultValue: 'Search protocols, endpoints and clients',
          })}
        />
        <CommandList>
          <CommandEmpty>
            {t('apiDocs.palette.empty', {
              defaultValue: 'No protocol, endpoint or client matches that.',
            })}
          </CommandEmpty>
          {groups.map((group) => (
            <CommandGroup key={group.kind} heading={group.label}>
              {group.commands.map((command) => (
                <ResultItem
                  key={command.id}
                  command={command}
                  onOpen={() => {
                    const query = searchInput.current?.value
                      .trim()
                      .toLowerCase()
                    onOpenChange(false)
                    if (command.to) {
                      const example = lifecycleNames.find(
                        (name) => name.toLowerCase() === query
                      )
                      props.onOpenGuide?.(command.to, example)
                      return
                    }
                    props.onOpenSection(command.anchor)
                    highlightSection(command.anchor)
                  }}
                />
              ))}
            </CommandGroup>
          ))}
        </CommandList>
      </Command>
    </CommandDialog>
  )
}
