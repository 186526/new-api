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
import { render, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { DecisionResult } from '../decision-result'
import { answered } from './decision-fixtures'
import { scoreEntry, scoreEntryWithoutRange } from './decision-score-fixture'

describe('Score decision answer', () => {
  // jsdom has no layout engine: `clientWidth` stays 0 and `Range` reports no
  // geometry, so the component would keep its 22px first paint and never
  // scale. These cases stub the two measurements the component reads — the
  // container width and the painted width of the string at the 22px cap — and
  // write the expected size out for every form. A driver that stops following
  // the measured width (a fixed size, or the old fixed container factor of
  // 5.4cqw, which would read 5.4px for the 100px card) fails here.
  const MEASURED_EM_PER_CHARACTER = 0.65
  let emPerCharacter = MEASURED_EM_PER_CHARACTER
  let containerWidth = 0

  function restoreProperty(
    target: object,
    key: string,
    descriptor: PropertyDescriptor | undefined
  ): void {
    if (descriptor === undefined) {
      Reflect.deleteProperty(target, key)
      return
    }
    Object.defineProperty(target, key, descriptor)
  }

  function stubLayout(): () => void {
    const widthDescriptor = Object.getOwnPropertyDescriptor(
      Element.prototype,
      'clientWidth'
    )
    const rectDescriptor = Object.getOwnPropertyDescriptor(
      Range.prototype,
      'getBoundingClientRect'
    )

    Object.defineProperty(Element.prototype, 'clientWidth', {
      configurable: true,
      get(this: Element) {
        return this.classList.contains('@container/systemone-score')
          ? containerWidth
          : 0
      },
    })
    Object.defineProperty(Range.prototype, 'getBoundingClientRect', {
      configurable: true,
      value(this: Range) {
        const painted = this.toString().length * 22 * emPerCharacter
        return new DOMRect(0, 0, painted, 26)
      },
    })

    return () => {
      restoreProperty(Element.prototype, 'clientWidth', widthDescriptor)
      restoreProperty(Range.prototype, 'getBoundingClientRect', rectDescriptor)
    }
  }

  describe('sizes the score from its measured width', () => {
    let restoreLayout = () => undefined as void

    beforeEach(() => {
      restoreLayout = stubLayout()
    })

    afterEach(() => {
      restoreLayout()
      containerWidth = 0
      emPerCharacter = MEASURED_EM_PER_CHARACTER
      document.body.removeAttribute('data-theme-font')
    })

    it.each([
      {
        form: 'a short score in a wide card',
        chars: 3,
        score: 0.6,
        range: false,
        width: 222,
        size: '22px',
      },
      {
        form: 'a short score in a narrow card',
        chars: 7,
        score: 0.6,
        range: true,
        width: 100,
        size: '21.31px',
      },
      {
        form: 'the longest 22-character fraction',
        chars: 22,
        score: 0.6153846153846154,
        range: true,
        width: 200,
        size: '13.56px',
      },
      {
        form: 'a 29-character magnitude the old factor overflowed',
        chars: 29,
        score: 1e24,
        range: true,
        width: 200,
        size: '10.29px',
      },
      {
        form: 'the 313-character largest double, floored',
        chars: 313,
        score: Number.MAX_VALUE,
        range: true,
        width: 420,
        size: '3px',
      },
    ])('sets $size for $form', ({ chars, score, range, width, size }) => {
      containerWidth = width
      const rendered = render(
        <DecisionResult
          answered={answered(
            range
              ? scoreEntry(0.9, 3, { score })
              : scoreEntryWithoutRange(0.9, score)
          )}
        />
      )

      const value = rendered.container.querySelector(
        '[data-slot="systemone-score-value"]'
      ) as HTMLElement
      const section = rendered.container.querySelector(
        '[class~="@container/systemone-score"]'
      )
      expect(section).not.toBeNull()
      expect(section?.contains(value)).toBe(true)

      expect(value.textContent).toHaveLength(chars)
      // The size is the element's own inline declaration, not a class: the
      // measured ratio cannot be expressed as a utility.
      expect(value.style.fontSize).toBe(size)
      expect(value.className).not.toContain('text-[')
      expect(value).toHaveClass('whitespace-nowrap', 'tabular-nums')

      const units = [...value.querySelectorAll('span')]
      if (range) {
        expect(units).toHaveLength(2)
        expect(units[1].textContent).toBe(' / 2')
      } else {
        expect(units).toHaveLength(1)
        expect(value.textContent).not.toContain('/')
      }
      for (const unit of units) {
        expect(unit).toHaveClass('whitespace-nowrap')
      }
    })

    it('refits when the font axis changes without a container or text change', async () => {
      containerWidth = 420
      render(
        <DecisionResult
          answered={answered(scoreEntry(0.9, 3, { score: 1e30 }))}
        />
      )
      const value = () =>
        document.querySelector(
          '[data-slot="systemone-score-value"]'
        ) as HTMLElement

      // The 35-character form at 0.65em per character in the 420px card.
      expect(value().style.fontSize).toBe('17.9px')

      // The wider face: same container, same text, no resize and no
      // `loadingdone`. Only the body's font axis changes, and that alone must
      // refit the number. Without the observer the size above is kept and the
      // string paints past the card.
      emPerCharacter = 0.8
      document.body.setAttribute('data-theme-font', 'sans')
      await waitFor(() => expect(value().style.fontSize).toBe('14.55px'))
    })

    it('watches the font axis on the body while the card is mounted and stops after', () => {
      const observe = vi.spyOn(MutationObserver.prototype, 'observe')
      const disconnect = vi.spyOn(MutationObserver.prototype, 'disconnect')

      const rendered = render(
        <DecisionResult
          answered={answered(scoreEntry(0.9, 3, { score: 1e30 }))}
        />
      )

      const axisCall = observe.mock.calls.find(
        ([target]) => target === document.body
      )
      expect(axisCall).toBeDefined()
      expect(axisCall?.[1]).toMatchObject({
        attributes: true,
        attributeFilter: ['data-theme-font', 'data-theme-preset'],
      })
      expect(disconnect).not.toHaveBeenCalled()

      rendered.unmount()
      expect(disconnect).toHaveBeenCalled()
    })

    it('clips the score at the value so an unfittable value cannot widen an ancestor', () => {
      containerWidth = 288
      render(
        <DecisionResult
          answered={answered(scoreEntry(0.9, 3, { score: Number.MAX_VALUE }))}
        />
      )
      const section = document.querySelector(
        '[class~="@container/systemone-score"]'
      ) as HTMLElement
      const value = section.querySelector(
        '[data-slot="systemone-score-value"]'
      ) as HTMLElement

      // 313 characters at the 3px floor are far wider than the card, so the
      // only thing keeping the string inside it is the overflow rule.
      expect(value.style.fontSize).toBe('3px')
      expect(value).toHaveClass('overflow-x-clip')
      // The clip belongs to the value, not the card: the card also holds the
      // probabilities trigger, whose focus ring paints outside its own box.
      expect(section).not.toHaveClass('overflow-x-clip')
      expect(section.className).not.toMatch(
        /(^|\s)(overflow-hidden|overflow-x-hidden)(\s|$)/
      )
    })
  })
})
