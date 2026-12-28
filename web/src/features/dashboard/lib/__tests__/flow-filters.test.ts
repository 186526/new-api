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

import { buildDashboardFlowData, buildFlowFilterOptions } from '../flow'
import { rows, topLimitRows } from './flow-fixtures'

describe('dashboard flow filters', () => {
  test('builds normal user token-group-model flow', () => {
    const result = buildDashboardFlowData(rows.slice(0, 2), 'quota', {
      role: 'user',
    })

    expect(result.summary.quota).toBe(150)
    expect(result.summary.tokens).toBe(60)
    expect(result.summary.requests).toBe(3)
    expect(
      result.flow.links.map((link) => [link.source, link.target, link.value])
    ).toEqual([
      ['group:vip', 'model:gpt-4.1', 150],
      ['token:11', 'group:vip', 150],
    ])
    expect(result.flow.nodes.some((node) => node.kind === 'channel')).toBe(
      false
    )
  })

  test('builds admin user-group-model-channel flow', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'admin',
    })

    expect(
      result.flow.links.map((link) => [link.source, link.target, link.value])
    ).toEqual([
      ['group:default', 'model:claude-4-sonnet', 70],
      ['group:vip', 'model:gpt-4.1', 150],
      ['model:claude-4-sonnet', 'channel:101', 70],
      ['model:gpt-4.1', 'channel:101', 100],
      ['model:gpt-4.1', 'channel:102', 50],
      ['user:1', 'group:vip', 150],
      ['user:2', 'group:default', 70],
    ])
  })

  test('builds root user-node-token-group-model-channel flow', () => {
    const result = buildDashboardFlowData(rows, 'requests', {
      role: 'root',
    })

    expect(
      result.flow.links.map((link) => [link.source, link.target, link.value])
    ).toEqual([
      ['group:default', 'model:claude-4-sonnet', 3],
      ['group:vip', 'model:gpt-4.1', 3],
      ['model:claude-4-sonnet', 'channel:101', 3],
      ['model:gpt-4.1', 'channel:101', 2],
      ['model:gpt-4.1', 'channel:102', 1],
      ['node:node-a', 'token:11', 3],
      ['node:node-b', 'token:22', 3],
      ['token:11', 'group:vip', 3],
      ['token:22', 'group:default', 3],
      ['user:1', 'node:node-a', 3],
      ['user:2', 'node:node-b', 3],
    ])
  })

  test('filters by selected users', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'admin',
      selectedUsers: ['user:2'],
    })

    expect(result.summary.quota).toBe(70)
    expect(
      result.flow.links.map((link) => [link.source, link.target, link.value])
    ).toEqual([
      ['group:default', 'model:claude-4-sonnet', 70],
      ['model:claude-4-sonnet', 'channel:101', 70],
      ['user:2', 'group:default', 70],
    ])
  })

  test('filters rows by selected flow nodes', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'admin',
      selectedNodes: [{ kind: 'model', id: 'model:gpt-4.1' }],
    })

    expect(result.summary.quota).toBe(150)
    expect(
      result.flow.links.map((link) => [link.source, link.target, link.value])
    ).toEqual([
      ['group:vip', 'model:gpt-4.1', 150],
      ['model:gpt-4.1', 'channel:101', 100],
      ['model:gpt-4.1', 'channel:102', 50],
      ['user:1', 'group:vip', 150],
    ])
  })

  test('combines node filters with OR inside a column and AND across columns', () => {
    const sameColumn = buildDashboardFlowData(rows, 'quota', {
      role: 'admin',
      selectedNodes: [
        { kind: 'model', id: 'model:gpt-4.1' },
        { kind: 'model', id: 'model:claude-4-sonnet' },
      ],
    })
    const crossColumn = buildDashboardFlowData(rows, 'quota', {
      role: 'admin',
      selectedNodes: [
        { kind: 'model', id: 'model:gpt-4.1' },
        { kind: 'channel', id: 'channel:101' },
      ],
    })

    expect(sameColumn.summary.quota).toBe(220)
    expect(crossColumn.summary.quota).toBe(100)
    expect(
      crossColumn.flow.links.map((link) => [
        link.source,
        link.target,
        link.value,
      ])
    ).toEqual([
      ['group:vip', 'model:gpt-4.1', 100],
      ['model:gpt-4.1', 'channel:101', 100],
      ['user:1', 'group:vip', 100],
    ])
  })

  test('combines user and node filters', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'admin',
      selectedUsers: ['user:1'],
      selectedNodes: [{ kind: 'channel', id: 'channel:101' }],
    })

    expect(result.summary.quota).toBe(100)
    expect(
      result.flow.links.map((link) => [link.source, link.target, link.value])
    ).toEqual([
      ['group:vip', 'model:gpt-4.1', 100],
      ['model:gpt-4.1', 'channel:101', 100],
      ['user:1', 'group:vip', 100],
    ])
  })

  test('reconnects links when a middle stage is hidden', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'admin',
      visibleStages: ['user', 'model', 'channel'],
    })

    expect(
      result.flow.links.map((link) => [link.source, link.target, link.value])
    ).toEqual([
      ['model:claude-4-sonnet', 'channel:101', 70],
      ['model:gpt-4.1', 'channel:101', 100],
      ['model:gpt-4.1', 'channel:102', 50],
      ['user:1', 'model:gpt-4.1', 150],
      ['user:2', 'model:claude-4-sonnet', 70],
    ])
    expect(result.flow.nodes.some((node) => node.kind === 'group')).toBe(false)
  })

  test('ignores stage filters that would leave fewer than two columns', () => {
    const result = buildDashboardFlowData(rows.slice(0, 2), 'quota', {
      role: 'user',
      visibleStages: ['model'],
    })

    expect(
      result.flow.links.map((link) => [link.source, link.target, link.value])
    ).toEqual([
      ['group:vip', 'model:gpt-4.1', 150],
      ['token:11', 'group:vip', 150],
    ])
  })

  test('builds user filter options with stable values', () => {
    const options = buildFlowFilterOptions(rows, 'quota')

    expect(
      options.users.map((user) => [user.value, user.label, user.valueLabel])
    ).toEqual([
      ['user:1', 'alice', '150'],
      ['user:2', 'bob', '70'],
    ])
    expect(options.users[0].color).not.toBe(options.users[1].color)
  })

  test('builds node filter options without applying top limits', () => {
    const result = buildDashboardFlowData(topLimitRows, 'quota', {
      role: 'admin',
      topNodeLimit: 1,
      overflowMode: 'aggregate',
    })

    expect(
      result.filterOptions.nodes.some(
        (option) => option.kind === 'model' && option.value === 'model:model-c'
      )
    ).toBe(true)
    expect(
      result.filterOptions.nodes
        .filter((option) => option.kind === 'model')
        .map((option) => [option.value, option.valueLabel])
    ).toEqual([
      ['model:model-a', '100'],
      ['model:model-b', '80'],
      ['model:model-c', '10'],
    ])
  })

  test('facets node filter options by selected nodes from other columns', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'root',
      selectedNodes: [{ kind: 'node', id: 'node:node-a' }],
    })
    const nodeOptions = result.filterOptions.nodes

    expect(
      nodeOptions
        .filter((option) => option.kind === 'node')
        .map((option) => [option.value, option.valueLabel])
    ).toEqual([
      ['node:node-a', '150'],
      ['node:node-b', '70'],
    ])
    expect(
      nodeOptions
        .filter((option) => option.kind === 'token')
        .map((option) => [option.value, option.valueLabel])
    ).toEqual([['token:11', '150']])
    expect(
      nodeOptions
        .filter((option) => option.kind === 'channel')
        .map((option) => [option.value, option.valueLabel])
    ).toEqual([
      ['channel:101', '100'],
      ['channel:102', '50'],
    ])
  })

  test('keeps same-column node options available for OR filtering', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'admin',
      selectedNodes: [{ kind: 'model', id: 'model:gpt-4.1' }],
    })

    expect(
      result.filterOptions.nodes
        .filter((option) => option.kind === 'model')
        .map((option) => [option.value, option.valueLabel])
    ).toEqual([
      ['model:gpt-4.1', '150'],
      ['model:claude-4-sonnet', '70'],
    ])
    expect(
      result.filterOptions.nodes
        .filter((option) => option.kind === 'channel')
        .map((option) => [option.value, option.valueLabel])
    ).toEqual([
      ['channel:101', '100'],
      ['channel:102', '50'],
    ])
  })

  test('combines user filters with faceted node filter options', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'root',
      selectedUsers: ['user:1'],
      selectedNodes: [{ kind: 'channel', id: 'channel:101' }],
    })

    expect(result.summary.quota).toBe(100)
    expect(
      result.filterOptions.nodes
        .filter((option) => option.kind === 'model')
        .map((option) => [option.value, option.valueLabel])
    ).toEqual([['model:gpt-4.1', '100']])
    expect(
      result.filterOptions.nodes
        .filter((option) => option.kind === 'channel')
        .map((option) => [option.value, option.valueLabel])
    ).toEqual([
      ['channel:101', '100'],
      ['channel:102', '50'],
    ])
  })

  test('ignores selected node filters for hidden stages', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'admin',
      visibleStages: ['user', 'model', 'channel'],
      selectedNodes: [{ kind: 'group', id: 'group:vip' }],
    })

    expect(result.summary.quota).toBe(220)
    expect(result.flow.nodes.some((node) => node.id === 'group:vip')).toBe(
      false
    )
  })
})
