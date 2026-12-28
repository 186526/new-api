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
import { describe, expect, test } from 'vitest'

import { buildDashboardFlowData } from '../flow'
import { topLimitRows } from './flow-fixtures'

describe('dashboard flow overflow', () => {
  test('aggregates overflow nodes into per-column Other buckets', () => {
    const result = buildDashboardFlowData(topLimitRows, 'quota', {
      role: 'admin',
      topNodeLimit: 2,
      overflowMode: 'aggregate',
      otherNodeLabel: (kind) => `Other ${kind}`,
    })
    const nodeIds = new Set(result.flow.nodes.map((node) => node.id))
    const otherUser = result.flow.nodes.find(
      (node) => node.id === 'user:__other__'
    )
    const otherFirstStepLink = result.flow.links.find(
      (link) =>
        link.source === 'user:__other__' && link.target === 'group:__other__'
    )
    const firstStepTotal = result.flow.links
      .filter((link) => link.source.startsWith('user:'))
      .reduce((sum, link) => sum + link.value, 0)

    expect(result.summary.quota).toBe(190)
    expect(firstStepTotal).toBe(190)
    expect(otherUser?.label).toBe('Other user')
    expect(otherFirstStepLink?.value).toBe(10)
    expect(nodeIds.has('user:3')).toBe(false)
    expect(nodeIds.has('group:free')).toBe(false)
    expect(nodeIds.has('model:model-c')).toBe(false)
    expect(nodeIds.has('channel:203')).toBe(false)
    expect(nodeIds.has('user:__other__')).toBe(true)
    expect(nodeIds.has('group:__other__')).toBe(true)
    expect(nodeIds.has('model:__other__')).toBe(true)
    expect(nodeIds.has('channel:__other__')).toBe(true)
  })

  test('hides overflow paths when overflow mode is hide', () => {
    const result = buildDashboardFlowData(topLimitRows, 'quota', {
      role: 'admin',
      topNodeLimit: 2,
      overflowMode: 'hide',
      otherNodeLabel: (kind) => `Other ${kind}`,
    })
    const nodeIds = new Set(result.flow.nodes.map((node) => node.id))
    const firstStepTotal = result.flow.links
      .filter((link) => link.source.startsWith('user:'))
      .reduce((sum, link) => sum + link.value, 0)

    expect(result.summary.quota).toBe(190)
    expect(firstStepTotal).toBe(180)
    expect(nodeIds.has('user:3')).toBe(false)
    expect(nodeIds.has('user:__other__')).toBe(false)
    expect(nodeIds.has('model:__other__')).toBe(false)
  })

  test('ranks top nodes using the selected flow metric', () => {
    const byQuota = buildDashboardFlowData(topLimitRows, 'quota', {
      role: 'admin',
      topNodeLimit: 1,
      overflowMode: 'aggregate',
    })
    const byRequests = buildDashboardFlowData(topLimitRows, 'requests', {
      role: 'admin',
      topNodeLimit: 1,
      overflowMode: 'aggregate',
    })
    const byTokens = buildDashboardFlowData(topLimitRows, 'tokens', {
      role: 'admin',
      topNodeLimit: 1,
      overflowMode: 'aggregate',
    })

    expect(byQuota.flow.nodes.some((node) => node.id === 'user:1')).toBe(true)
    expect(byRequests.flow.nodes.some((node) => node.id === 'user:2')).toBe(
      true
    )
    expect(byTokens.flow.nodes.some((node) => node.id === 'user:3')).toBe(true)
  })

  test('applies top limits only to visible stages', () => {
    const result = buildDashboardFlowData(topLimitRows, 'quota', {
      role: 'admin',
      visibleStages: ['user', 'model'],
      topNodeLimit: 1,
      overflowMode: 'aggregate',
    })
    const nodeIds = new Set(result.flow.nodes.map((node) => node.id))

    expect(nodeIds.has('user:1')).toBe(true)
    expect(nodeIds.has('user:__other__')).toBe(true)
    expect(nodeIds.has('model:model-a')).toBe(true)
    expect(nodeIds.has('model:__other__')).toBe(true)
    expect(nodeIds.has('group:__other__')).toBe(false)
    expect(nodeIds.has('channel:__other__')).toBe(false)
    expect(
      result.flow.links.map((link) => [link.source, link.target, link.value])
    ).toEqual([
      ['user:__other__', 'model:__other__', 90],
      ['user:1', 'model:model-a', 100],
    ])
  })

  test('applies top limits after node filters', () => {
    const result = buildDashboardFlowData(topLimitRows, 'quota', {
      role: 'admin',
      selectedNodes: [{ kind: 'model', id: 'model:model-c' }],
      topNodeLimit: 1,
      overflowMode: 'aggregate',
    })
    const nodeIds = new Set(result.flow.nodes.map((node) => node.id))

    expect(result.summary.quota).toBe(10)
    expect(nodeIds.has('model:model-c')).toBe(true)
    expect(nodeIds.has('model:__other__')).toBe(false)
    expect(
      result.flow.links.map((link) => [link.source, link.target, link.value])
    ).toEqual([
      ['group:free', 'model:model-c', 10],
      ['model:model-c', 'channel:203', 10],
      ['user:3', 'group:free', 10],
    ])
  })
})
