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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useState, type ReactNode } from 'react'
import { I18nextProvider } from 'react-i18next'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { PasskeySection } from '../passkey-section'
import { defaults, testI18n } from './passkey-fixture'

export function Fixture(props: {
  rpId?: string
  origins?: string
  legacy?: string
  children?: ReactNode
}) {
  const [container, setContainer] = useState<HTMLDivElement | null>(null)
  const [client] = useState(
    () =>
      new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      })
  )
  return (
    <I18nextProvider i18n={testI18n}>
      <QueryClientProvider client={client}>
        <div ref={setContainer} />
        <SettingsPageProvider actionsContainer={container}>
          {props.children ?? (
            <PasskeySection
              defaultValues={{
                ...defaults,
                'passkey.rp_id': props.rpId ?? '',
                'passkey.legacy_rp_ids': props.legacy ?? '',
                'passkey.origins': props.origins ?? defaults['passkey.origins'],
              }}
            />
          )}
        </SettingsPageProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
}
