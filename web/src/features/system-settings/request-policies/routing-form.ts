import type { TFunction } from 'i18next'
import { z } from 'zod'

import { parseHttpStatusCodeRules } from '@/lib/http-status-code-rules'

import { gatewayDraft, gatewayOption, policyError } from './gateway-policy'

const modelName = z
  .string()
  .min(1)
  .regex(/^[^\s,?#]+$/)
  .refine(
    (value) =>
      !value.includes('..') && new TextEncoder().encode(value).length <= 255
  )
const aliases = z.array(
  z.strictObject({
    name: modelName,
    members: z
      .array(
        z.strictObject({ model: modelName, provider: z.string().optional() })
      )
      .min(1)
      .max(64),
    cross_provider_failover: z.boolean().optional(),
  })
)

export function validDecisionAliases(raw: string): boolean {
  try {
    const list = aliases.parse(JSON.parse(raw))
    const names = new Set(list.map((alias) => alias.name))
    return (
      names.size === list.length &&
      list.every((alias) => {
        const keys = new Set(
          alias.members.map((member) =>
            JSON.stringify([member.model, member.provider ?? ''])
          )
        )
        return (
          keys.size === alias.members.length &&
          alias.members.every((member) => !names.has(member.model))
        )
      })
    )
  } catch {
    return false
  }
}

export function createRoutingPolicySchema(t: TFunction) {
  return z.object({
    decision_setting: z.object({
      enabled: z.boolean(),
      aliases: z
        .string()
        .refine(validDecisionAliases, t('Invalid decision aliases')),
    }),
    gateway_policy: z.object({
      rules: z.string().superRefine((value, context) => {
        const message = policyError(value, t)
        if (message) context.addIssue({ code: 'custom', message })
      }),
    }),
    RetryTimes: z.number().int().min(0).max(99),
    AutomaticRetryStatusCodes: z
      .string()
      .refine(
        (value) => parseHttpStatusCodeRules(value).ok,
        t('Invalid status code rules')
      ),
    channel_affinity_setting: z.object({
      enabled: z.boolean(),
      session_mode: z.enum(['', 'off', 'prefer', 'strict']),
      switch_on_success: z.boolean(),
      keep_on_channel_disabled: z.boolean(),
      max_entries: z.number().int().min(0),
      default_ttl_seconds: z.number().int().min(0),
      rules: z.string().superRefine((value, context) => {
        try {
          const rules: unknown = JSON.parse(value)
          if (!Array.isArray(rules)) {
            context.addIssue({
              code: 'custom',
              message: t('Rules JSON must be an array'),
            })
          }
        } catch {
          context.addIssue({
            code: 'custom',
            message: t('Invalid rules JSON format'),
          })
        }
      }),
    }),
  })
}

export type RoutingPolicyFormValues = z.infer<
  ReturnType<typeof createRoutingPolicySchema>
>

export function routingPolicyFormValues(
  options: Record<string, string>
): RoutingPolicyFormValues {
  return {
    decision_setting: {
      enabled: options['decision_setting.enabled'] !== 'false',
      aliases: options['decision_setting.aliases'] || '[]',
    },
    gateway_policy: { rules: gatewayDraft(options[gatewayOption]) },
    RetryTimes: Number(options.RetryTimes),
    AutomaticRetryStatusCodes: options.AutomaticRetryStatusCodes,
    channel_affinity_setting: {
      enabled: options['channel_affinity_setting.enabled'] === 'true',
      session_mode: (options['channel_affinity_setting.session_mode'] ||
        '') as RoutingPolicyFormValues['channel_affinity_setting']['session_mode'],
      switch_on_success:
        options['channel_affinity_setting.switch_on_success'] === 'true',
      keep_on_channel_disabled:
        options['channel_affinity_setting.keep_on_channel_disabled'] === 'true',
      max_entries: Number(options['channel_affinity_setting.max_entries']),
      default_ttl_seconds: Number(
        options['channel_affinity_setting.default_ttl_seconds']
      ),
      rules: options['channel_affinity_setting.rules'] || '[]',
    },
  }
}

export function routingPolicyOptions(
  values: RoutingPolicyFormValues
): Record<string, string> {
  return {
    'decision_setting.enabled': String(values.decision_setting.enabled),
    'decision_setting.aliases': values.decision_setting.aliases,
    [gatewayOption]: values.gateway_policy.rules,
    RetryTimes: String(values.RetryTimes),
    AutomaticRetryStatusCodes: values.AutomaticRetryStatusCodes,
    ...Object.fromEntries(
      Object.entries(values.channel_affinity_setting).map(([key, value]) => [
        `channel_affinity_setting.${key}`,
        String(value),
      ])
    ),
  }
}
