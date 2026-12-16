import { describe, expect, it } from 'vitest'

import {
  defaultEvictPlaceholder,
  evictPlaceholderTokens,
  imageCompressionDefaults,
  imageCompressionSchema,
  readImageCompressionSettings,
} from '../image-compression-settings'

describe('image compression settings', () => {
  it('hydrates saved scope and numeric values while keeping compression disabled by default', () => {
    expect(
      readImageCompressionSettings({
        'image_compression_setting.channel_ids': '12, 14',
        'image_compression_setting.min_bytes_kb': '2048',
      })
    ).toMatchObject({
      enabled: false,
      channel_ids: '12, 14',
      min_bytes_kb: 2048,
    })
  })

  it('rejects a target edge above the dimension threshold at the target field', () => {
    const policy = imageCompressionSchema.safeParse({
      ...imageCompressionDefaults,
      max_dimension: 4096,
    })
    expect(policy.error?.issues[0]?.path).toEqual(['max_dimension'])
  })

  it('allows the target edge above an inactive threshold', () => {
    expect(
      imageCompressionSchema.safeParse({
        ...imageCompressionDefaults,
        threshold_enabled: false,
        max_dimension: 4096,
      }).success
    ).toBe(true)
  })

  it('rejects malformed excluded model globs', () => {
    const result = imageCompressionSchema.safeParse({
      ...imageCompressionDefaults,
      exclude_model_patterns: 'gpt-[1-3],gemini-[',
    })
    expect(result.error?.issues[0]?.path).toEqual(['exclude_model_patterns'])
  })

  it('rejects nonpositive and nonnumeric channel IDs', () => {
    for (const channel_ids of ['0', '-12', '1, admin']) {
      expect(
        imageCompressionSchema.safeParse({
          ...imageCompressionDefaults,
          channel_ids,
        }).success
      ).toBe(false)
    }
  })

  it('hydrates the eviction fields and keeps eviction disabled by default', () => {
    expect(
      readImageCompressionSettings({
        'image_compression_setting.evict_enabled': 'true',
        'image_compression_setting.evict_max_images': '20',
        'image_compression_setting.evict_keep_newest': '2',
        'image_compression_setting.evict_low_watermark_percent': '60',
        'image_compression_setting.evict_placeholder': 'gone',
      })
    ).toMatchObject({
      evict_enabled: true,
      evict_max_images: 20,
      evict_keep_newest: 2,
      evict_low_watermark_percent: 60,
      evict_placeholder: 'gone',
    })
    expect(imageCompressionDefaults.evict_enabled).toBe(false)
    expect(imageCompressionDefaults.evict_keep_newest).toBe(2)
    expect(imageCompressionDefaults.evict_low_watermark_percent).toBe(60)
  })

  it('rejects eviction values outside their ranges', () => {
    for (const overrides of [
      { evict_max_images: 257 },
      { evict_keep_newest: 65 },
      { evict_low_watermark_percent: 9 },
      { evict_low_watermark_percent: 91 },
    ]) {
      expect(
        imageCompressionSchema.safeParse({
          ...imageCompressionDefaults,
          ...overrides,
        }).success
      ).toBe(false)
    }
  })

  it('rejects a placeholder over 512 bytes', () => {
    expect(
      imageCompressionSchema.safeParse({
        ...imageCompressionDefaults,
        evict_placeholder: 'a'.repeat(513),
      }).success
    ).toBe(false)
  })

  it('lists the placeholder tokens the backend expands and uses the path default', () => {
    expect([...evictPlaceholderTokens]).toEqual([
      '{kind}',
      '{tool}',
      '{path}',
      '{mb}',
      '{mime}',
      '{id}',
    ])
    expect(defaultEvictPlaceholder).toContain('{path}')
    expect(
      imageCompressionSchema.safeParse({
        ...imageCompressionDefaults,
        evict_placeholder: defaultEvictPlaceholder,
      }).success
    ).toBe(true)
  })
})
