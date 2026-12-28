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
import type { TFunction } from 'i18next'
import { z } from 'zod'

export const gatewayOption = 'gateway_policy.rules'

const quota = z.int().min(0).max(2147483647)
const limit = z
  .strictObject({
    group: z.string().optional(),
    token_id: z.int().nonnegative().optional(),
    round: quota.optional(),
    session: quota.optional(),
  })
  .refine((value) => Boolean(value.round || value.session))

const rolling = z
  .strictObject({
    user_id: z.int().nonnegative().optional(),
    token_id: z.int().nonnegative().optional(),
    group: z
      .string()
      .refine((value) => value === value.trim())
      .optional(),
    window: z.enum(['1h', '24h', '7d', '30d']),
    quota: quota.positive(),
  })
  .refine(
    (value) =>
      [value.user_id, value.token_id, value.group].filter(Boolean).length === 1
  )

const member = z.strictObject({
  model: z
    .string()
    .refine((value) => value.trim().length > 0 && !value.startsWith('jev')),
  context: z.int().positive(),
  vision: z.boolean().optional(),
  cheap: z.boolean().optional(),
})

const route = z.strictObject({
  name: z.string().regex(/^(?!jev)[^\s/]+$/),
  groups: z.array(z.string()).optional(),
  token_ids: z.array(z.int().positive()).optional(),
  peak_start: z.int().min(0).max(23).optional(),
  peak_end: z.int().min(0).max(24).optional(),
  prune: z.boolean().optional(),
  members: z.array(member).refine((items) => items.some((item) => !item.cheap)),
})

export const gatewayPolicy = z
  .strictObject({
    enabled: z.boolean().default(true),
    public_fetch: z.boolean().default(false),
    summary_model: z.string().default(''),
    summary_group: z.string().default(''),
    health: z.boolean().default(true),
    health_ewma: z.boolean().optional(),
    cache_diff: z.boolean().default(true),
    replay: z.boolean().default(true),
    replay_capture: z.boolean().optional(),
    sample_percent: z.int().min(0).max(100).default(1),
    shadow_quota: quota.default(0),
    intent_model: z
      .string()
      .regex(/^(?:jev.*)?$/)
      .default(''),
    intent_group: z.string().default(''),
    routes: z.array(route).default([]),
    limits: z.array(limit).default([]),
    rolling: z.array(rolling).optional(),
    experiments: z
      .array(
        z.strictObject({
          version: z.string().min(1).max(64),
          mode: z.enum(['canary', 'mirror']),
          model: z.string().trim().min(1),
          channel_id: z.int().positive(),
          percent: z.int().min(0).max(100),
          user_id: z.int().nonnegative().optional(),
          token_id: z.int().nonnegative().optional(),
          group: z.string().optional(),
        })
      )
      .max(128)
      .refine(
        (items) =>
          new Set(items.map((item) => item.version)).size === items.length
      )
      .optional(),
    exact_cache: z
      .strictObject({
        version: z.string().min(1).max(64),
        models: z.array(z.string().trim().min(1)).min(1),
      })
      .optional(),
  })
  .superRefine((policy, context) => {
    const names = new Set(policy.routes.map((item) => item.name))
    if (names.has(policy.summary_model)) {
      context.addIssue({ code: 'custom', path: ['summary_model'] })
    }
    policy.routes.forEach((item, index) => {
      if (
        policy.routes.findIndex((other) => other.name === item.name) !== index
      ) {
        context.addIssue({ code: 'custom', path: ['routes', index, 'name'] })
      }
      item.members.forEach((entry, position) => {
        if (names.has(entry.model)) {
          context.addIssue({
            code: 'custom',
            path: ['routes', index, 'members', position, 'model'],
          })
        }
      })
    })
  })

export type GatewayPolicy = z.infer<typeof gatewayPolicy>

export const gatewayExample = {
  ...gatewayPolicy.parse({}),
  replay_capture: false,
  intent_model: 'jev-latest',
  intent_group: 'default',
  summary_model: 'gpt-4o-mini',
  summary_group: 'default',
  routes: [
    {
      name: 'auto-chat',
      groups: ['default'],
      token_ids: [1],
      peak_start: 9,
      peak_end: 18,
      prune: true,
      members: [
        { model: 'gpt-4o', context: 128000, vision: true },
        { model: 'gpt-4o-mini', context: 128000, cheap: true },
      ],
    },
  ],
  limits: [{ group: 'default', token_id: 1, round: 1000, session: 10000 }],
} satisfies GatewayPolicy

export function gatewayDraft(raw: string | undefined): string {
  if (raw === undefined) return JSON.stringify(gatewayPolicy.parse({}), null, 2)
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch (error) {
    if (error instanceof SyntaxError) return raw
    throw error
  }
}

export function policyError(raw: string, t: TFunction): string | undefined {
  try {
    const parsed = gatewayPolicy.safeParse(JSON.parse(raw))
    if (parsed.success) return
    const issue = parsed.error.issues[0]
    const field = [
      ...issue.path,
      ...(issue.code === 'unrecognized_keys' ? issue.keys : []),
    ].join('.')
    return t('Check the gateway policy field {{field}}.', {
      field: field || gatewayOption,
    })
  } catch (error) {
    if (error instanceof SyntaxError) return t('Invalid rules JSON format')
    throw error
  }
}
