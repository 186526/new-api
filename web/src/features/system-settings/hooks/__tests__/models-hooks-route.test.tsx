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
import { isRedirect } from '@tanstack/react-router'
import { describe, expect, it } from 'vitest'

import { Route as ModelsSectionRoute } from '@/routes/_authenticated/system-settings/models/$section'

function modelsHooksRedirect() {
  const beforeLoad = ModelsSectionRoute.options.beforeLoad
  if (!beforeLoad) throw new Error('Models section has no beforeLoad guard')
  try {
    beforeLoad({ params: { section: 'hooks' } } as never)
  } catch (cause) {
    return cause
  }
  throw new Error('Models hooks did not redirect')
}

describe('models hooks redirect', () => {
  it('permanently redirects the saved models hooks path to the Hook page', () => {
    const answer = modelsHooksRedirect()
    expect(isRedirect(answer)).toBe(true)
    if (!isRedirect(answer)) throw new Error('not a redirect')
    expect(answer.options).toMatchObject({
      to: '/system-settings/hooks/$section',
      params: { section: 'scripts' },
      statusCode: 308,
      replace: true,
    })
  })
})
