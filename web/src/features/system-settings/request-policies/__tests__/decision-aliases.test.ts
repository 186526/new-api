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

import {
  routingPolicyFormValues,
  routingPolicyOptions,
  validDecisionAliases,
} from '../routing-form'

describe('Decision aliases', () => {
  const members = [
    { model: 'gpt-6-luna', provider: 'openai' },
    { model: 'jev-latest', provider: 'typesafe' },
  ]
  const alias = {
    name: 'decision-fast',
    members,
    cross_provider_failover: true,
  }
  it('preserves the provider order and failover option', () => {
    const options = {
      'decision_setting.aliases': JSON.stringify([alias]),
      'decision_setting.enabled': 'false',
    }
    expect(validDecisionAliases(options['decision_setting.aliases'])).toBe(true)
    expect(
      routingPolicyOptions(routingPolicyFormValues(options))
    ).toMatchObject(options)
  })
  it('rejects duplicates, invalid names and nested aliases', () => {
    for (const extra of [
      alias,
      { name: 'a b', members },
      { name: 'a', members: [{ model: alias.name }] },
      { name: 'b', members: [...members, ...members] },
    ]) {
      expect(validDecisionAliases(JSON.stringify([alias, extra]))).toBe(false)
    }
  })
})
