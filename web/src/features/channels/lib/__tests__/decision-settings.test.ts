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
import { expect, it } from 'vitest'

import { buildSettingJSON, CHANNEL_FORM_DEFAULT_VALUES } from '../channel-form'
import { decisionSettings, validDecisionModels } from '../decision-settings'

it('stores explicit conversion grants and model limits separately', () => {
  const base = {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    type: 66,
    name: 'decisions',
    models: 'decision',
  }
  expect(JSON.parse(buildSettingJSON(base))).not.toHaveProperty('decision')
  const decision = {
    provider: 'dynamo',
    loss: ['flatten_messages'],
    enabled: true,
  }
  const models = { decision: { max_images: 1, question_types: ['choice'] } }
  expect(
    JSON.parse(
      buildSettingJSON({
        ...base,
        decision,
        decisionModels: JSON.stringify(models),
      })
    )
  ).toMatchObject({ decision: { ...decision, models } })
})
it('validates path and model overrides', () => {
  for (const path of [
    '//example.com',
    '/../v1',
    '/api?q=1',
    'https://example.com',
  ]) {
    expect(decisionSettings.safeParse({ path }).success).toBe(false)
  }
  for (const limits of [
    { max_images: -1 },
    { loss: ['flatten_messages'] },
    { media: ['invalid'] },
  ]) {
    expect(validDecisionModels(JSON.stringify({ alias: limits }))).toBe(false)
  }
})
