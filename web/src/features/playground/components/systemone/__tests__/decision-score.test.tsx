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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'

import { DecisionResult } from '../decision-result'
import { answered, entry, type DecisionAnswerEntry } from './decision-fixtures'

const LEGEND = [
  { level: '0', label: 'unsure' },
  { level: '1', label: 'fairly sure' },
  { level: '2', label: 'certain' },
]

const LEVEL_PROBABILITIES = [
  { name: '0', value: 0.1 },
  { name: '1', value: 0.6 },
  { name: '2', value: 0.3 },
]

function scoreEntry(
  confidence: number | null,
  levelCount: number | undefined = 3,
  options: {
    score?: number
    legend?: { level: string; label: string }[]
    probabilities?: { name: string; value: number }[]
  } = {}
): DecisionAnswerEntry {
  return entry(
    'quality',
    {
      type: 'score',
      score: options.score ?? 0.6,
      confidence,
      legend: options.legend ?? LEGEND,
      probabilities: options.probabilities ?? LEVEL_PROBABILITIES,
    },
    levelCount === undefined ? {} : { levelCount }
  )
}

function scoreEntryWithoutRange(
  confidence: number | null,
  score = 0.6
): DecisionAnswerEntry {
  return entry('quality', {
    type: 'score',
    score,
    confidence,
    legend: LEGEND,
    probabilities: LEVEL_PROBABILITIES,
  })
}

function show(
  confidence: number | null,
  levelCount?: number,
  options: {
    score?: number
    legend?: { level: string; label: string }[]
    probabilities?: { name: string; value: number }[]
  } = {}
) {
  return render(
    <DecisionResult
      answered={answered(scoreEntry(confidence, levelCount, options))}
    />
  )
}

function levels(container: HTMLElement) {
  return [
    ...container.querySelectorAll('[data-slot="systemone-score-level"]'),
  ] as HTMLElement[]
}

// jsdom keeps `margin-inline` as its two longhand properties, and reading the
// shorthand back is empty, so the insets are read one side at a time.
function inlineInsets(row: HTMLElement) {
  return {
    start: Number.parseFloat(row.style.marginInlineStart),
    end: Number.parseFloat(row.style.marginInlineEnd),
  }
}

describe('Score decision answer', () => {
  it('writes the score and its submitted range once and marks its place on the scale', () => {
    const { container } = show(0.9)

    const value = container.querySelector(
      '[data-slot="systemone-score-value"]'
    ) as HTMLElement
    expect(value.textContent).toBe('0.6 / 2')
    const markers = container.querySelectorAll(
      '[data-slot="systemone-score-marker"]'
    )
    expect(markers).toHaveLength(1)
    expect(markers[0]).toHaveStyle({ left: '30%' })
    expect(levels(container).map((level) => level.textContent)).toEqual([
      '0',
      '1',
      '2',
    ])
    for (const [index, level] of levels(container).entries()) {
      expect(level).toHaveStyle({ left: `${index * 50}%` })
    }
  })

  it('drops the marker onto its own track so it never covers a level number', () => {
    const { container } = show(0.9, 3, { score: 1 })

    const marker = container.querySelector(
      '[data-slot="systemone-score-marker"]'
    ) as HTMLElement
    expect(marker).toHaveStyle({ left: '50%' })

    const markerTrack = marker.parentElement as HTMLElement
    const levelRow = levels(container)[0].parentElement as HTMLElement
    expect(markerTrack).not.toBe(levelRow)
    expect(markerTrack.contains(levels(container)[0])).toBe(false)
    expect(
      levelRow.querySelector('[data-slot="systemone-score-marker"]')
    ).toBeNull()
  })

  it('anchors the edge level numbers inward so they cannot overflow', () => {
    const { container } = show(0.9)

    expect(levels(container)[0]).toHaveStyle({ left: '0%' })
    expect(levels(container)[0].style.transform).toBe('')
    expect(levels(container)[2]).toHaveStyle({ left: '100%' })
    expect(levels(container)[2].style.transform).toBe('translateX(-100%)')
  })

  it('labels a probability row by its level number, not by the legend position', async () => {
    const user = userEvent.setup()
    const { container } = render(
      <DecisionResult
        answered={answered(
          scoreEntry(0.9, 3, {
            legend: [
              { level: '0', label: 'unsure' },
              { level: '2', label: 'certain' },
            ],
            probabilities: [
              { name: '0', value: 0.1 },
              { name: '2', value: 0.9 },
            ],
          })
        )}
      />
    )

    expect(levels(container).map((level) => level.textContent)).toEqual([
      '0',
      '1',
      '2',
    ])
    expect(
      container.querySelectorAll('[data-slot="systemone-score-marker"]')
    ).toHaveLength(1)

    await user.click(screen.getByRole('button', { name: 'Show probabilities' }))

    expect(screen.getByText('unsure').closest('li')).toHaveTextContent('0')
    expect(screen.getByText('certain').closest('li')).toHaveTextContent('2')
    expect(
      within(
        screen.getByText('certain').closest('li') as HTMLElement
      ).getByText('90%')
    ).toBeInTheDocument()
  })

  it('orders the probability rows by level number whatever order the response used', async () => {
    const user = userEvent.setup()
    render(
      <DecisionResult
        answered={answered(
          scoreEntry(0.9, 3, {
            probabilities: [
              { name: '2', value: 0.9 },
              { name: '0', value: 0.05 },
              { name: '1', value: 0.05 },
            ],
          })
        )}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Show probabilities' }))

    const rows = within(
      screen.getByRole('list', { name: 'Level probabilities' })
    ).getAllByRole('listitem')
    expect(rows.map((row) => row.textContent)).toEqual([
      '0unsure5%',
      '1fairly sure5%',
      '2certain90%',
    ])
  })

  it('writes a level with no legend label once, as its level number', async () => {
    const user = userEvent.setup()
    render(
      <DecisionResult
        answered={answered(
          scoreEntry(0.9, 3, {
            legend: [],
            probabilities: [{ name: '1', value: 1 }],
          })
        )}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Show probabilities' }))

    const row = within(
      screen.getByRole('list', { name: 'Level probabilities' })
    ).getByRole('listitem')
    expect(row.textContent).toBe('1' + '100%')
  })

  it('keeps the scale ticking every level when the legend is sparse and the probabilities are fewer', () => {
    const { container } = show(0.9, 3, {
      legend: [
        { level: '0', label: 'unsure' },
        { level: '2', label: 'certain' },
      ],
      probabilities: [
        { name: '0', value: 0 },
        { name: '2', value: 1 },
      ],
    })

    expect(levels(container).map((level) => level.textContent)).toEqual([
      '0',
      '1',
      '2',
    ])
    expect(
      container.querySelectorAll('[data-slot="systemone-score-level"]')
    ).toHaveLength(3)
  })

  it('keeps 11 level numbers equally spaced when the submitted question had 10 levels', () => {
    const { container } = render(
      <DecisionResult
        answered={answered(
          scoreEntry(0.9, 11, {
            score: 5,
            legend: [],
            probabilities: [{ name: '5', value: 1 }],
          })
        )}
      />
    )

    const numbers = levels(container)
    expect(numbers.map((level) => level.textContent)).toEqual(
      Array.from({ length: 11 }, (_, position) => String(position))
    )
    for (const [index, level] of numbers.entries()) {
      expect(level).toHaveStyle({ left: `${index * 10}%` })
    }
    expect(
      container.querySelector('[data-slot="systemone-score-marker"]')
    ).toHaveStyle({ left: '50%' })
  })

  it('wraps a long level label instead of widening the probabilities list', async () => {
    const user = userEvent.setup()
    const label =
      'the receipt total, the tax line and the printed timestamp all agree'
    render(
      <DecisionResult
        answered={answered(
          scoreEntry(0.9, 3, {
            legend: [{ level: '1', label }],
            probabilities: [{ name: '1', value: 1 }],
          })
        )}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Show probabilities' }))

    expect(screen.getByText(label)).toHaveClass('break-words')
  })

  it('names each level with the probability the response reported for it', async () => {
    const user = userEvent.setup()
    show(0.9)

    await user.click(screen.getByRole('button', { name: 'Show probabilities' }))

    expect(screen.getByText('Level probabilities')).toBeInTheDocument()
    const row = screen.getByText('fairly sure').closest('li') as HTMLElement
    expect(within(row).getByText('60%')).toBeInTheDocument()
    expect(
      within(screen.getByText('unsure').closest('li') as HTMLElement).getByText(
        '10%'
      )
    ).toBeInTheDocument()
    expect(
      within(
        screen.getByText('certain').closest('li') as HTMLElement
      ).getByText('30%')
    ).toBeInTheDocument()
  })

  it('opens the level probabilities when confidence is strictly below 0.3', () => {
    show(0.29)

    expect(screen.getByText('Level probabilities')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Hide probabilities' })
    ).toHaveAttribute('aria-expanded', 'true')
  })

  it('keeps the level probabilities closed at exactly 0.3', () => {
    show(0.3)

    expect(screen.queryByText('Level probabilities')).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Show probabilities' })
    ).toHaveAttribute('aria-expanded', 'false')
  })

  it('opens the level probabilities when confidence is zero', () => {
    show(0)

    expect(screen.getByText('Level probabilities')).toBeInTheDocument()
  })

  it('leaves the probabilities closed and the confidence line empty when confidence is missing', () => {
    show(null)

    expect(screen.queryByText(/^Confidence/)).toBeNull()
    expect(screen.queryByText('Level probabilities')).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Show probabilities' })
    ).toHaveAttribute('aria-expanded', 'false')
  })

  it('toggles the level probabilities with Enter and Space', async () => {
    const user = userEvent.setup()
    show(0.9)

    const trigger = screen.getByRole('button', { name: 'Show probabilities' })
    trigger.focus()
    await user.keyboard('{Enter}')
    expect(screen.getByText('Level probabilities')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Hide probabilities' })
    ).toHaveAttribute('aria-expanded', 'true')

    await user.keyboard(' ')
    expect(screen.queryByText('Level probabilities')).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Show probabilities' })
    ).toHaveAttribute('aria-expanded', 'false')
  })

  it('shows only the known score when the submitted question had no range', async () => {
    const user = userEvent.setup()
    const { container } = render(
      <DecisionResult answered={answered(scoreEntryWithoutRange(0.9))} />
    )

    expect(screen.getByText('0.6')).toBeInTheDocument()
    expect(screen.queryByText('0.6 / 2')).toBeNull()
    expect(
      container.querySelector('[data-slot="systemone-score-marker"]')
    ).toBeNull()
    expect(
      container.querySelector('[data-slot="systemone-score-level"]')
    ).toBeNull()

    await user.click(screen.getByRole('button', { name: 'Show probabilities' }))
    expect(
      within(screen.getByText('1').closest('li') as HTMLElement).getByText(
        '60%'
      )
    ).toBeInTheDocument()
  })

  it('does not invent a range when the submitted question named one level', () => {
    render(
      <DecisionResult
        answered={answered(
          entry(
            'quality',
            {
              type: 'score',
              score: 0,
              confidence: null,
              legend: [],
              probabilities: [],
            },
            { levelCount: 1 }
          )
        )}
      />
    )

    expect(screen.getByText('0')).toBeInTheDocument()
    expect(screen.queryByText('0 / 0')).toBeNull()
    expect(
      document.querySelector('[data-slot="systemone-score-marker"]')
    ).toBeNull()
  })

  it('reapplies the default when a new response arrives', async () => {
    const user = userEvent.setup()
    const { rerender } = render(
      <DecisionResult answered={answered(scoreEntry(0.29))} />
    )

    expect(screen.getByText('Level probabilities')).toBeInTheDocument()

    rerender(<DecisionResult answered={answered(scoreEntry(0.8))} />)
    expect(screen.queryByText('Level probabilities')).toBeNull()
    expect(screen.getByText(/^Confidence/)).toHaveTextContent('Confidence 80%')

    rerender(<DecisionResult answered={answered(scoreEntry(0.1))} />)
    expect(screen.getByText('Level probabilities')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Hide probabilities' }))
    expect(screen.queryByText('Level probabilities')).toBeNull()
    rerender(<DecisionResult answered={answered(scoreEntry(0.2))} />)
    expect(screen.getByText('Level probabilities')).toBeInTheDocument()
  })

  it.each([
    { edge: 'first level', score: 0, left: '0%' },
    { edge: 'last level', score: 2, left: '100%' },
    { edge: 'clamped low', score: -1, left: '0%' },
    { edge: 'clamped high', score: 5, left: '100%' },
  ])(
    'keeps the $edge marker inside the track at any container width',
    ({ score, left }) => {
      const { container } = show(0.9, 3, { score })

      const marker = container.querySelector(
        '[data-slot="systemone-score-marker"]'
      ) as HTMLElement
      const track = marker.parentElement as HTMLElement
      const levelRow = levels(container)[0].parentElement as HTMLElement
      const markerWidth = Number.parseFloat(marker.style.width)
      const trackInsets = inlineInsets(track)

      expect(marker).toHaveStyle({ left })
      expect(marker).toHaveClass('-translate-x-1/2')
      // The marker is offset by a percentage of the row, so half of it would
      // hang outside at either end without an inset to absorb it. Comparing the
      // inset to the marker half in pixels holds at every container width.
      expect(markerWidth).toBeGreaterThan(0)
      expect(trackInsets.start).toBeGreaterThanOrEqual(markerWidth / 2)
      expect(trackInsets.end).toBeGreaterThanOrEqual(markerWidth / 2)
      // The numbers reserve the same inset, so ticks and numbers stay aligned.
      expect(inlineInsets(levelRow)).toEqual(trackInsets)
    }
  )

  // jsdom has no layout engine: scrollWidth, clientWidth and
  // getBoundingClientRect stay 0 at any width, so a pixel assertion here would
  // pass on a card that visibly overflows in a browser. These cases pin what
  // the browser relies on instead. The score type is capped at 22px and follows
  // the named container below that, so it shrinks with the card under any body
  // face instead of stepping through fixed widths; the amount and its `/ max`
  // range stay separate nowrap units, so no break can leave a second line that
  // reads as a number of its own. The fractions are the shortest and longest
  // forms the contract can print: the parser takes any finite double, and a
  // negative 19-digit amount plus its range is 27 characters. 160/180/200px are
  // the narrow cards this fixed; the browser measurements behind them are
  // recorded in the commit, not run here.
  const LONG_FRACTIONS = [
    '0.6153846153846154',
    '0.00000012345678901235',
    '-0.00000012345678901235',
  ]

  function scoreValue(container: HTMLElement): HTMLElement {
    const value = container.querySelector('[data-slot="systemone-score-value"]')
    expect(value).not.toBeNull()
    return value as HTMLElement
  }

  it.each(
    [160, 180, 200].flatMap((width) =>
      LONG_FRACTIONS.flatMap((score) => [
        { width, score, range: true },
        { width, score, range: false },
      ])
    )
  )(
    'keeps the $score score on one line inside a $width px card (range: $range)',
    ({ width, score, range }) => {
      const rendered = render(
        <div style={{ width: `${width}px` }}>
          <DecisionResult
            answered={answered(
              range
                ? scoreEntry(0.9, 3, { score: Number(score) })
                : scoreEntryWithoutRange(0.9, Number(score))
            )}
          />
        </div>
      )

      const value = scoreValue(rendered.container)
      const scoreSection = rendered.container.querySelector(
        '[class~="@container/systemone-score"]'
      )
      expect(scoreSection).not.toBeNull()
      expect(scoreSection?.contains(value)).toBe(true)

      // A number may not break anywhere; the card shrinks the type instead of
      // wrapping the value, and the cap keeps the wide card unchanged.
      expect(value).toHaveClass('whitespace-nowrap', 'tabular-nums')
      expect(value).not.toHaveClass('wrap-anywhere')
      expect(value).toHaveClass('text-[min(22px,5.4cqw)]')
      expect(value).not.toHaveClass('text-[22px]')

      const units = [...value.querySelectorAll('span')]
      if (range) {
        expect(units).toHaveLength(2)
        expect(units[0].textContent).toContain(score)
        expect(units[0]).toHaveClass('whitespace-nowrap')
        expect(units[1].textContent).toBe(' / 2')
        expect(units[1]).toHaveClass('whitespace-nowrap')
      } else {
        expect(units).toHaveLength(1)
        expect(units[0].textContent).toContain(score)
        expect(units[0]).toHaveClass('whitespace-nowrap')
        expect(value.textContent).not.toContain('/')
      }
    }
  )
})
