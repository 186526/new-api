import { describe, expect, test } from 'vitest'

import { MODEL_FETCHABLE_TYPES } from '../../constants'

const CHANNEL_TYPE_VOLCENGINE = 45

describe('VolcEngine model discovery', () => {
  test('offers upstream discovery for VolcEngine channels', () => {
    expect(MODEL_FETCHABLE_TYPES.has(CHANNEL_TYPE_VOLCENGINE)).toBe(true)
  })
})
