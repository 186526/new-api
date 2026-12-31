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
import { describe, expect, it } from 'vitest'

import { gatewayDraft, gatewayExample, gatewayPolicy } from '../gateway-policy'

describe('gateway policy document', () => {
  it('preserves legacy replay documents without opting in to new fields', () => {
    expect(gatewayDraft(undefined)).not.toContain('replay_capture')
    expect(gatewayDraft(undefined)).not.toContain('health_ewma')
    expect(gatewayPolicy.parse({ health_ewma: true }).health_ewma).toBe(true)
    expect(gatewayPolicy.parse({ replay: true })).not.toHaveProperty(
      'replay_capture'
    )
  })
  it.each([true, false])('preserves explicit capture mode %s', (capture) => {
    const policy = { replay: true, replay_capture: capture }
    expect(gatewayPolicy.parse(policy)).toMatchObject(policy)
  })
  it('accepts the template and applies the server defaults to a partial policy', () => {
    expect(gatewayPolicy.parse(gatewayExample)).toEqual(gatewayExample)
    expect(gatewayPolicy.parse({})).toMatchObject({
      enabled: true,
      sample_percent: 1,
      routes: [],
      limits: [],
      shadow_quota: 0,
    })
  })
  it('accepts decision model names and aliases for intent', () => {
    for (const model of ['decision-fast', 'gpt-6-luna', 'jev-latest']) {
      expect(gatewayPolicy.parse({ intent_model: model }).intent_model).toBe(
        model
      )
    }
  })
  const example = gatewayExample.routes[0]
  it.each([
    { rolling: [{ user_id: 3, group: 'x', quota: 10, window: '1h' }] },
    { rolling: [{ group: 'x', quota: 10, window: '2d' }] },
    { rolling: [{ token_id: 2, quota: 0, window: '24h' }] },
    { health_ewma: 1 },
    { sample_percent: 101 },
    { replay_capture: 'false' },
    { shadow_quota: 2147483648 },
    { intent_model: 'invalid model' },
    { unknown: true },
    { limits: [{ group: 'vip' }] },
    { limits: [{ round: -1 }] },
    { routes: [example, example] },
    { routes: [{ ...example, peak_start: 24 }] },
    {
      routes: [
        { ...example, members: [{ model: 'm', context: 1, cheap: true }] },
      ],
    },
    { routes: [example], summary_model: example.name },
    {
      routes: [{ ...example, members: [{ model: example.name, context: 1 }] }],
    },
  ])('rejects %j', (policy) => {
    expect(gatewayPolicy.safeParse(policy).success).toBe(false)
  })
})
