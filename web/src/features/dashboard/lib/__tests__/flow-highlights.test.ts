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

import type { FlowQuotaDataItem } from '../../types'
import { buildDashboardFlowData } from '../flow'
import { rows } from './flow-fixtures'

describe('dashboard flow highlights', () => {
  test('highlights full paths that contain the active user node', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'root',
      activeNode: { kind: 'user', id: 'user:1' },
    })
    const nodeState = new Map(
      result.flow.nodes.map((node) => [
        node.id,
        { highlighted: node.highlighted, dimmed: node.dimmed },
      ])
    )
    const linkState = new Map(
      result.flow.links.map((link) => [
        `${link.source}->${link.target}`,
        { highlighted: link.highlighted, dimmed: link.dimmed },
      ])
    )

    expect(nodeState.get('user:1')).toEqual({
      highlighted: true,
      dimmed: false,
    })
    expect(nodeState.get('node:node-a')).toEqual({
      highlighted: true,
      dimmed: false,
    })
    expect(nodeState.get('model:gpt-4.1')).toEqual({
      highlighted: true,
      dimmed: false,
    })
    expect(nodeState.get('channel:101')).toEqual({
      highlighted: true,
      dimmed: false,
    })
    expect(nodeState.get('user:2')).toEqual({
      highlighted: false,
      dimmed: true,
    })
    expect(linkState.get('user:1->node:node-a')).toEqual({
      highlighted: true,
      dimmed: false,
    })
    expect(linkState.get('model:gpt-4.1->channel:101')).toEqual({
      highlighted: true,
      dimmed: false,
    })
    expect(linkState.get('model:claude-4-sonnet->channel:101')).toEqual({
      highlighted: false,
      dimmed: true,
    })
  })

  test('highlights full paths that traverse the active link', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'root',
      activeLink: { source: 'model:gpt-4.1', target: 'channel:101' },
    })
    const nodeState = new Map(
      result.flow.nodes.map((node) => [
        node.id,
        { highlighted: node.highlighted, dimmed: node.dimmed },
      ])
    )
    const linkState = new Map(
      result.flow.links.map((link) => [
        `${link.source}->${link.target}`,
        { highlighted: link.highlighted, dimmed: link.dimmed },
      ])
    )

    expect(linkState.get('model:gpt-4.1->channel:101')).toEqual({
      highlighted: true,
      dimmed: false,
    })
    expect(linkState.get('model:gpt-4.1->channel:102')).toEqual({
      highlighted: false,
      dimmed: true,
    })
    expect(nodeState.get('user:1')).toEqual({
      highlighted: true,
      dimmed: false,
    })
    expect(nodeState.get('node:node-a')).toEqual({
      highlighted: true,
      dimmed: false,
    })
    expect(nodeState.get('user:2')).toEqual({
      highlighted: false,
      dimmed: true,
    })
  })

  test('highlights shared aggregate edges when they contain an active path', () => {
    const sharedRows: FlowQuotaDataItem[] = [
      {
        user_id: 1,
        username: 'alice',
        use_group: 'vip',
        channel_id: 101,
        channel_name: 'east',
        model_name: 'gpt-4.1',
        quota: 100,
        token_used: 40,
        count: 2,
      },
      {
        user_id: 2,
        username: 'bob',
        use_group: 'vip',
        channel_id: 101,
        channel_name: 'east',
        model_name: 'gpt-4.1',
        quota: 50,
        token_used: 20,
        count: 1,
      },
    ]
    const result = buildDashboardFlowData(sharedRows, 'quota', {
      role: 'admin',
      activeNode: { kind: 'user', id: 'user:1' },
    })
    const sharedLink = result.flow.links.find(
      (link) => link.source === 'group:vip' && link.target === 'model:gpt-4.1'
    )
    const inactiveUserLink = result.flow.links.find(
      (link) => link.source === 'user:2' && link.target === 'group:vip'
    )

    expect(sharedLink?.value).toBe(150)
    expect(sharedLink?.highlighted).toBe(true)
    expect(sharedLink?.dimmed).toBe(false)
    expect(inactiveUserLink?.highlighted).toBe(false)
    expect(inactiveUserLink?.dimmed).toBe(true)
  })

  test('does not emit highlight states without a visible active node', () => {
    const withoutActive = buildDashboardFlowData(rows, 'quota', {
      role: 'root',
    })
    const hiddenActive = buildDashboardFlowData(rows, 'quota', {
      role: 'root',
      visibleStages: ['node', 'token'],
      activeNode: { kind: 'user', id: 'user:1' },
    })

    expect(
      withoutActive.flow.nodes.every(
        (node) => node.highlighted === undefined && node.dimmed === undefined
      )
    ).toBe(true)
    expect(
      withoutActive.flow.links.every(
        (link) => link.highlighted === undefined && link.dimmed === undefined
      )
    ).toBe(true)
    expect(
      hiddenActive.flow.nodes.every(
        (node) => node.highlighted === undefined && node.dimmed === undefined
      )
    ).toBe(true)
    expect(
      hiddenActive.flow.links.every(
        (link) => link.highlighted === undefined && link.dimmed === undefined
      )
    ).toBe(true)
  })
})
