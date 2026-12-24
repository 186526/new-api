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
import { describe, expect, test } from 'vitest'

import type { LogOtherData } from '../../../types'
import { SafeguardVerdictPanel } from '../details/safeguard-verdict-panel'

describe('safeguard verdict panel', () => {
  test('omits the section when the log carries no judgement', () => {
    render(<SafeguardVerdictPanel other={{}} />)
    expect(screen.queryByText('Safety judgement')).toBeNull()
  })

  test('shows a flagged call with the judge, the action and its reason', () => {
    const other: LogOtherData = {
      newapi_safeguard_classifier: {
        model: 'jev-latest',
        backend: 'systemone',
        status: 'ok',
        action: 'block',
        flagged: true,
        results: [
          { id: 'toolu_1', flagged: true, explanation: 'reads a private key' },
        ],
      },
    }
    render(<SafeguardVerdictPanel other={other} />)
    expect(screen.getByText('Safety judgement')).toBeInTheDocument()
    expect(screen.getByText('Flagged')).toBeInTheDocument()
    expect(screen.getByText('systemone / jev-latest')).toBeInTheDocument()
    expect(screen.getByText('reads a private key')).toBeInTheDocument()
  })

  test('shows the note a stream hook wrote', () => {
    render(
      <SafeguardVerdictPanel other={{ newapi_hook_observation: 'slow tail' }} />
    )
    expect(screen.getByText('Hook observation')).toBeInTheDocument()
    expect(screen.getByText('slow tail')).toBeInTheDocument()
  })
})
