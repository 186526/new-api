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
import { expect, it } from 'vitest'

import { ModelConnections } from '../components/model-connections'
import { model } from './metadata-editing-fixture'

it('preserves decision limits for each concrete model and channel', () => {
  render(
    <ModelConnections
      model={{
        ...model,
        bound_channels: [
          {
            name: 'TypeSafe',
            type: 65,
            decisions: [
              {
                model: 'jev-latest',
                provider: 'typesafe',
                protocol: 'systemone',
                question_types: ['noul', 'choice'],
                media: ['image', 'multipart'],
                max_questions: 8,
                max_images: 2,
                context: 64000,
              },
              {
                model: 'jev-preview',
                provider: 'typesafe',
                protocol: 'systemone',
                question_types: ['choice'],
                media: ['none'],
              },
            ],
          },
          {
            name: 'OpenAI',
            type: 1,
            decisions: [
              {
                model: 'gpt-6-luna',
                provider: 'openai',
                protocol: 'openai_decisions',
                question_types: ['predicate'],
                media: ['remote'],
              },
            ],
          },
        ],
      }}
    />
  )
  const latest = screen.getByRole('row', { name: /jev-latest/ })
  expect(latest).toHaveTextContent('noul · choice')
  expect(latest).toHaveTextContent('Images · Multipart')
  expect(latest).toHaveTextContent('64000')
  const preview = screen.getByRole('row', { name: /jev-preview/ })
  expect(preview).toHaveTextContent('None')
  expect(preview).toHaveTextContent('Default')
  expect(preview).not.toHaveTextContent('64000')
  const gpt = screen.getByRole('row', { name: /gpt-6-luna/ })
  expect(gpt).toHaveTextContent('OpenAI Decisions')
  expect(gpt).toHaveTextContent('Remote images')
})

it('keeps the existing connections view when decision details are absent', () => {
  render(
    <ModelConnections
      model={{ ...model, bound_channels: [{ name: 'Regular chat', type: 1 }] }}
    />
  )
  expect(screen.getByText('Regular chat')).toBeVisible()
  expect(screen.queryByRole('heading', { name: 'Decision models' })).toBeNull()
})
