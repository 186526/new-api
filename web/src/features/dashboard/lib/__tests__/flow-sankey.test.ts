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
import { assert, describe, expect, test } from 'vitest'

import { buildDashboardFlowData, buildFlowSankeySpec } from '../flow'
import { rows } from './flow-fixtures'

describe('dashboard flow sankey', () => {
  test('builds Sankey spec with quota token request tooltips', () => {
    const result = buildDashboardFlowData(rows.slice(0, 1), 'quota', {
      role: 'root',
    })
    const flowSpec = buildFlowSankeySpec(result.flow, 'Flow')
    const values = flowSpec.data[0].values[0]
    const aliceNode = values.nodes.find(
      (node: Record<string, unknown>) => node.key === 'user:1'
    )
    const userNodeLink = values.links.find(
      (link: Record<string, unknown>) =>
        link.source === 'user:1' && link.target === 'node:node-a'
    )

    expect(flowSpec.type).toBe('sankey')
    expect(flowSpec.title.text).toBe('Flow')
    expect(flowSpec.emphasis).toEqual({ enable: false })
    expect(flowSpec.tooltip.mark.visible({ datum: aliceNode })).toBe(true)
    expect(flowSpec.tooltip.mark.visible({ datum: userNodeLink })).toBe(true)
    expect(flowSpec.animation).toBe(false)
    expect(values.nodes.length).toBe(6)
    expect(values.links.length).toBe(5)
    expect(aliceNode?.name).toBe('alice')
    expect(userNodeLink?.linkColor).toMatch(/^rgba\(/)

    const tooltipRows = flowSpec.tooltip.mark.content
    expect(
      tooltipRows
        .filter((row: Record<string, unknown>) =>
          typeof row.visible === 'function'
            ? row.visible({ datum: userNodeLink })
            : true
        )
        .map((row: Record<string, unknown>) => [
          row.key,
          typeof row.value === 'function'
            ? row.value({ datum: userNodeLink })
            : row.value,
        ])
    ).toEqual([
      ['Quota', '100'],
      ['Tokens', '40'],
      ['Requests', '2'],
      ['Share', '100.0%'],
    ])
  })

  test('draws labels and the active node outline in the theme text color', () => {
    const result = buildDashboardFlowData(rows.slice(0, 1), 'quota', {
      role: 'root',
      activeNode: { kind: 'user', id: 'user:1' },
    })
    const flowSpec = buildFlowSankeySpec(
      result.flow,
      'Flow',
      undefined,
      undefined,
      'rgba(245, 245, 245, 1.00)'
    )
    const aliceNode = flowSpec.data[0].values[0].nodes.find(
      (node: Record<string, unknown>) => node.key === 'user:1'
    )

    expect(flowSpec.label.style.fill).toBe('rgba(245, 245, 245, 1.00)')
    expect(flowSpec.node.style.stroke({ datum: aliceNode })).toBe(
      'rgba(245, 245, 245, 1.00)'
    )
  })

  test('maps active flow highlight states into the Sankey spec', () => {
    const result = buildDashboardFlowData(rows, 'quota', {
      role: 'root',
      activeNode: { kind: 'user', id: 'user:1' },
    })
    const flowSpec = buildFlowSankeySpec(result.flow, 'Flow')
    const values = flowSpec.data[0].values[0]
    const aliceNode = values.nodes.find(
      (node: Record<string, unknown>) => node.key === 'user:1'
    )
    const bobNode = values.nodes.find(
      (node: Record<string, unknown>) => node.key === 'user:2'
    )
    const highlightedLink = values.links.find(
      (link: Record<string, unknown>) =>
        link.source === 'model:gpt-4.1' && link.target === 'channel:101'
    )
    const dimmedLink = values.links.find(
      (link: Record<string, unknown>) =>
        link.source === 'model:claude-4-sonnet' && link.target === 'channel:101'
    )
    const nodeOpacity = flowSpec.node.style.fillOpacity
    const linkOpacity = flowSpec.link.style.fillOpacity

    expect(flowSpec.emphasis).toEqual({ enable: false })
    assert.isDefined(aliceNode)
    assert.isDefined(bobNode)
    assert.isDefined(highlightedLink)
    assert.isDefined(dimmedLink)
    expect(aliceNode.highlighted).toBe(true)
    expect(bobNode.dimmed).toBe(true)
    expect(highlightedLink.highlighted).toBe(true)
    expect(dimmedLink.dimmed).toBe(true)
    expect(nodeOpacity(aliceNode)).toBe(1)
    expect(nodeOpacity(bobNode)).toBe(0.18)
    expect(linkOpacity(highlightedLink)).toBe(0.86)
    expect(linkOpacity(dimmedLink)).toBe(0.08)
    expect(highlightedLink.zIndex).toBeGreaterThan(dimmedLink.zIndex)
  })
})
