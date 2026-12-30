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
import { defaultAutoReasoningPolicy } from '../models/auto-reasoning-policy'
import { imageCompressionDefaults } from '../request-policies/image-compression-settings'

const image = {
  id: 'image-1',
  kind: 'image',
  source: 'tool_result',
  mimeType: 'image/png',
  bytes: 2097152,
  width: 2400,
  height: 1600,
  turnIndex: 0,
  isRemote: false,
}
const request = { model: 'gpt-5', group: 'default' }
const nativeRequest = { ...request, mappedModel: request.model, channelId: 1 }
const imagePolicy = { ...nativeRequest, images: [image], limit: 3 }
const compression = { ...imageCompressionDefaults, enabled: true }

export const lifecycleExamples = {
  media: {
    input: { items: [image] },
    script: `media.on({ kind: 'image' }).addHook(() => ({
  action: 'replace',
  text: 'YOU ARE NOT ALLOWED TO READ MULTIMEDIA IN THIS SESSION, USE TEXT MESSAGE ONLY',
}))`,
  },
  reasoning: {
    input: {
      ...nativeRequest,
      effort: '',
      explicitlyDisabled: false,
      config: { ...defaultAutoReasoningPolicy, enabled: true },
      summary: {
        estimatedTokens: 750,
        messageCount: 3,
        toolCount: 4,
        imageCount: 0,
      },
      defaultDecision: { effort: 'low', applied: true, reason: 'tier' },
    },
    script: `reasoning.on().addHook(ctx => {
  if (ctx.explicitlyDisabled) return { action: 'skip' }
  if (ctx.summary.toolCount > 3) return { action: 'apply', effort: 'high' }
  if (ctx.summary.estimatedTokens < 1000) return { action: 'apply', effort: 'low' }
  return { action: 'default' }
})`,
  },
  imageCompression: {
    input: {
      ...imagePolicy,
      config: compression,
      defaultDecision: compression,
    },
    script: `imageCompression.on().addHook(ctx => ctx.images.map(image => {
  if (image.bytes < 200 * 1024) return { id: image.id, action: 'skip' }
  return {
    id: image.id, action: 'compress',
    maxDimension: image.source === 'tool_result' ? 1024 : 2048,
    quality: 75, format: 'jpeg',
  }
}))`,
  },
  imageEviction: {
    input: {
      ...imagePolicy,
      config: { ...compression, evict_enabled: true },
      defaultDecision: { keep: [image.id] },
    },
    script: `imageEviction.on().addHook(ctx => ({
  action: 'apply',
  keep: ctx.images.slice(-Math.min(3, ctx.limit || 3)).map(image => image.id),
  placeholder: '[Older image removed]',
}))`,
  },
  toolPolicy: {
    input: { ...request, tools: ['search', 'lookup'] },
    script: `toolPolicy.on().addHook(ctx => ({
  action: 'apply', allow: ctx.tools.slice(0, 1), choice: 'auto',
}))`,
  },
  toolResult: {
    input: { items: [{ ...request, text: 'Result' }] },
    script: `toolResult.on().addHook(ctx => ({
  action: 'apply', text: ctx.text.slice(0, 4000),
}))`,
  },
  context: {
    input: { ...request, turns: 20 },
    script: `context.on().addHook(ctx => {
  if (ctx.turns <= 12) return { action: 'default' }
  return { action: 'apply', keepLast: 12 }
})`,
  },
  sampling: {
    input: request,
    script: `sampling.on().addHook(() => ({ action: 'apply', maxTokens: 2048 }))`,
  },
  routing: {
    input: { ...request, toolCount: 0, imageCount: 0 },
    script: `routing.on().addHook(ctx => {
  if (ctx.imageCount || ctx.toolCount) return { action: 'default' }
  return { action: 'apply', model: 'gpt-5-mini' }
})`,
  },
  retry: {
    input: { ...request, status: 429, attempt: 2 },
    script: `retry.on().addHook(ctx => {
  if (ctx.attempt >= 2) return { action: 'skip' }
  return { action: 'default' }
})`,
  },
  streamFrame: {
    input: { ...request, text: 'hello', previous: 'hello' },
    script: `streamFrame.on().addHook(ctx => {
  if (ctx.text === ctx.previous) return { action: 'apply', text: '' }
  return { action: 'default' }
})`,
  },
  finish: {
    input: { ...request, usage: {} },
    script: `finish.on().addHook(ctx => ({ action: 'apply', note: ctx.model }))`,
  },
}

export type Lifecycle = keyof typeof lifecycleExamples

export function isLifecycle(mode: string): mode is Lifecycle {
  return Object.hasOwn(lifecycleExamples, mode)
}

export const lifecycleNames = Object.keys(lifecycleExamples).filter(isLifecycle)
