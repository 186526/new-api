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
import { useNavigate } from '@tanstack/react-router'
import { SearchIcon } from 'lucide-react'
import { useEffect, useMemo } from 'react'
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
import { useMediaQuery } from '@/hooks/use-media-query'

import type { ApiProtocolId } from '../constants'
import {
  buildCommandIndex,
  highlightSection,
  type DocsCommand,
} from '../lib/command-index'

type DocsCommandPaletteProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
}

/**
 * Opens one protocol section from the keyboard: the URL hash carries the
 * anchor so the address bar shows a link to what is on screen, the section
 * scrolls into view, and it keeps a ring for a moment so the reader sees which
 * of the search hits was opened.
 */
function useOpenSection() {
  const navigate = useNavigate()
  const reducedMotion = useMediaQuery('(prefers-reduced-motion: reduce)')

  return (anchor: ApiProtocolId) => {
    // A result whose anchor is already in the address triggers no route change,
    // so the scroll cannot be left to the page's hash effect.
    const scrollToSection = () => {
      document.querySelector<HTMLElement>(`#${anchor}`)?.scrollIntoView({
        behavior: reducedMotion ? 'auto' : 'smooth',
        block: 'start',
      })
    }
    void navigate({ to: '/docs', hash: anchor })
    // The dialog holds the page still until it has finished closing, so the
    // scroll waits one frame instead of fighting the fades.
    requestAnimationFrame(scrollToSection)
    highlightSection(anchor)
  }
}

function ResultItem(
  props: { command: DocsCommand } & { onOpen: () => void }
) {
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
 * The docs search panel: `Cmd`/`Ctrl`+`K` from anywhere on the page, then a
 * protocol name, an endpoint path or a client name. The index is built in the
 * browser from `API_PROTOCOLS`, so no request is made and every protocol is
 * findable even while the filter bar shows one group.
 */
export function DocsCommandPalette(props: DocsCommandPaletteProps) {
  const { t } = useTranslation()
  const groups = useMemo(() => buildCommandIndex(t), [t])
  const openSection = useOpenSection()

  const { onOpenChange, open } = props

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key.toLowerCase() !== 'k') return
      if (!event.metaKey && !event.ctrlKey) return
      event.preventDefault()
      onOpenChange(!open)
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
      <Command>
        <CommandInput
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
                    onOpenChange(false)
                    openSection(command.anchor)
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
