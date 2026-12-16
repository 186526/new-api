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
import { normalizeJsonForComparison, removeTrailingSlash } from '../utils'
import type { WaffoPancakeBinding } from '../waffo-pancake-settings-section'
import type { PayMethod } from '../waffo-settings-section'
import type { PaymentFormValues } from './payment-form-schema'

export type PaymentOptionUpdate = {
  key: string
  value: string | number | boolean
}

export function parseWaffoPayMethods(value: string): PayMethod[] {
  try {
    const parsed = JSON.parse(value || '[]')
    return Array.isArray(parsed) ? parsed : []
  } catch {
    return []
  }
}

export function toPaymentSnapshot(
  values: PaymentFormValues,
  waffoPayMethodsJson: string
) {
  return {
    PayAddress: removeTrailingSlash(values.PayAddress),
    EpayId: values.EpayId.trim(),
    EpayKey: values.EpayKey.trim(),
    Price: values.Price,
    MinTopUp: values.MinTopUp,
    CustomCallbackAddress: removeTrailingSlash(values.CustomCallbackAddress),
    PayMethods: values.PayMethods.trim(),
    AmountOptions: values.AmountOptions.trim(),
    AmountDiscount: values.AmountDiscount.trim(),
    StripeApiSecret: values.StripeApiSecret.trim(),
    StripeWebhookSecret: values.StripeWebhookSecret.trim(),
    StripePriceId: values.StripePriceId.trim(),
    StripeUnitPrice: values.StripeUnitPrice,
    StripeMinTopUp: values.StripeMinTopUp,
    StripePromotionCodesEnabled: values.StripePromotionCodesEnabled,
    CreemApiKey: values.CreemApiKey.trim(),
    CreemWebhookSecret: values.CreemWebhookSecret.trim(),
    CreemTestMode: values.CreemTestMode,
    CreemProducts: values.CreemProducts.trim(),
    WaffoEnabled: values.WaffoEnabled,
    WaffoSandbox: values.WaffoSandbox,
    WaffoMerchantId: values.WaffoMerchantId.trim(),
    WaffoCurrency: values.WaffoCurrency.trim() || 'USD',
    WaffoUnitPrice: values.WaffoUnitPrice,
    WaffoMinTopUp: values.WaffoMinTopUp,
    WaffoNotifyUrl: values.WaffoNotifyUrl.trim(),
    WaffoReturnUrl: values.WaffoReturnUrl.trim(),
    WaffoPublicCert: values.WaffoPublicCert.trim(),
    WaffoSandboxPublicCert: values.WaffoSandboxPublicCert.trim(),
    WaffoApiKey: values.WaffoApiKey.trim(),
    WaffoPrivateKey: values.WaffoPrivateKey.trim(),
    WaffoSandboxApiKey: values.WaffoSandboxApiKey.trim(),
    WaffoSandboxPrivateKey: values.WaffoSandboxPrivateKey.trim(),
    WaffoPayMethods: waffoPayMethodsJson,
    WaffoPancakeMerchantID: values.WaffoPancakeMerchantID.trim(),
    WaffoPancakePrivateKey: values.WaffoPancakePrivateKey.trim(),
    WaffoPancakeReturnURL: removeTrailingSlash(
      values.WaffoPancakeReturnURL.trim()
    ),
  }
}

export function collectPaymentOptionUpdates(
  sanitized: ReturnType<typeof toPaymentSnapshot>,
  initial: ReturnType<typeof toPaymentSnapshot>
): PaymentOptionUpdate[] {
  const updates: PaymentOptionUpdate[] = []

  if (sanitized.PayAddress !== initial.PayAddress) {
    updates.push({ key: 'PayAddress', value: sanitized.PayAddress })
  }

  if (sanitized.EpayId !== initial.EpayId) {
    updates.push({ key: 'EpayId', value: sanitized.EpayId })
  }

  if (sanitized.EpayKey && sanitized.EpayKey !== initial.EpayKey) {
    updates.push({ key: 'EpayKey', value: sanitized.EpayKey })
  }

  if (sanitized.Price !== initial.Price) {
    updates.push({ key: 'Price', value: sanitized.Price })
  }

  if (sanitized.MinTopUp !== initial.MinTopUp) {
    updates.push({ key: 'MinTopUp', value: sanitized.MinTopUp })
  }

  if (sanitized.CustomCallbackAddress !== initial.CustomCallbackAddress) {
    updates.push({
      key: 'CustomCallbackAddress',
      value: sanitized.CustomCallbackAddress,
    })
  }

  if (
    normalizeJsonForComparison(sanitized.PayMethods) !==
    normalizeJsonForComparison(initial.PayMethods)
  ) {
    updates.push({ key: 'PayMethods', value: sanitized.PayMethods })
  }

  if (
    normalizeJsonForComparison(sanitized.AmountOptions) !==
    normalizeJsonForComparison(initial.AmountOptions)
  ) {
    updates.push({
      key: 'payment_setting.amount_options',
      value: sanitized.AmountOptions,
    })
  }

  if (
    normalizeJsonForComparison(sanitized.AmountDiscount) !==
    normalizeJsonForComparison(initial.AmountDiscount)
  ) {
    updates.push({
      key: 'payment_setting.amount_discount',
      value: sanitized.AmountDiscount,
    })
  }

  if (
    sanitized.StripeApiSecret &&
    sanitized.StripeApiSecret !== initial.StripeApiSecret
  ) {
    updates.push({ key: 'StripeApiSecret', value: sanitized.StripeApiSecret })
  }

  if (
    sanitized.StripeWebhookSecret &&
    sanitized.StripeWebhookSecret !== initial.StripeWebhookSecret
  ) {
    updates.push({
      key: 'StripeWebhookSecret',
      value: sanitized.StripeWebhookSecret,
    })
  }

  if (sanitized.StripePriceId !== initial.StripePriceId) {
    updates.push({ key: 'StripePriceId', value: sanitized.StripePriceId })
  }

  if (sanitized.StripeUnitPrice !== initial.StripeUnitPrice) {
    updates.push({ key: 'StripeUnitPrice', value: sanitized.StripeUnitPrice })
  }

  if (sanitized.StripeMinTopUp !== initial.StripeMinTopUp) {
    updates.push({ key: 'StripeMinTopUp', value: sanitized.StripeMinTopUp })
  }

  if (
    sanitized.StripePromotionCodesEnabled !==
    initial.StripePromotionCodesEnabled
  ) {
    updates.push({
      key: 'StripePromotionCodesEnabled',
      value: sanitized.StripePromotionCodesEnabled,
    })
  }

  if (sanitized.CreemApiKey && sanitized.CreemApiKey !== initial.CreemApiKey) {
    updates.push({ key: 'CreemApiKey', value: sanitized.CreemApiKey })
  }

  if (
    sanitized.CreemWebhookSecret &&
    sanitized.CreemWebhookSecret !== initial.CreemWebhookSecret
  ) {
    updates.push({
      key: 'CreemWebhookSecret',
      value: sanitized.CreemWebhookSecret,
    })
  }

  if (sanitized.CreemTestMode !== initial.CreemTestMode) {
    updates.push({ key: 'CreemTestMode', value: sanitized.CreemTestMode })
  }

  if (
    normalizeJsonForComparison(sanitized.CreemProducts) !==
    normalizeJsonForComparison(initial.CreemProducts)
  ) {
    updates.push({ key: 'CreemProducts', value: sanitized.CreemProducts })
  }

  if (sanitized.WaffoEnabled !== initial.WaffoEnabled) {
    updates.push({ key: 'WaffoEnabled', value: sanitized.WaffoEnabled })
  }

  if (sanitized.WaffoSandbox !== initial.WaffoSandbox) {
    updates.push({ key: 'WaffoSandbox', value: sanitized.WaffoSandbox })
  }

  if (sanitized.WaffoMerchantId !== initial.WaffoMerchantId) {
    updates.push({ key: 'WaffoMerchantId', value: sanitized.WaffoMerchantId })
  }

  if (sanitized.WaffoCurrency !== initial.WaffoCurrency) {
    updates.push({ key: 'WaffoCurrency', value: sanitized.WaffoCurrency })
  }

  if (sanitized.WaffoUnitPrice !== initial.WaffoUnitPrice) {
    updates.push({ key: 'WaffoUnitPrice', value: sanitized.WaffoUnitPrice })
  }

  if (sanitized.WaffoMinTopUp !== initial.WaffoMinTopUp) {
    updates.push({ key: 'WaffoMinTopUp', value: sanitized.WaffoMinTopUp })
  }

  if (sanitized.WaffoNotifyUrl !== initial.WaffoNotifyUrl) {
    updates.push({ key: 'WaffoNotifyUrl', value: sanitized.WaffoNotifyUrl })
  }

  if (sanitized.WaffoReturnUrl !== initial.WaffoReturnUrl) {
    updates.push({ key: 'WaffoReturnUrl', value: sanitized.WaffoReturnUrl })
  }

  if (sanitized.WaffoPublicCert !== initial.WaffoPublicCert) {
    updates.push({ key: 'WaffoPublicCert', value: sanitized.WaffoPublicCert })
  }

  if (sanitized.WaffoSandboxPublicCert !== initial.WaffoSandboxPublicCert) {
    updates.push({
      key: 'WaffoSandboxPublicCert',
      value: sanitized.WaffoSandboxPublicCert,
    })
  }

  if (sanitized.WaffoApiKey) {
    updates.push({ key: 'WaffoApiKey', value: sanitized.WaffoApiKey })
  }

  if (sanitized.WaffoPrivateKey) {
    updates.push({ key: 'WaffoPrivateKey', value: sanitized.WaffoPrivateKey })
  }

  if (sanitized.WaffoSandboxApiKey) {
    updates.push({
      key: 'WaffoSandboxApiKey',
      value: sanitized.WaffoSandboxApiKey,
    })
  }

  if (sanitized.WaffoSandboxPrivateKey) {
    updates.push({
      key: 'WaffoSandboxPrivateKey',
      value: sanitized.WaffoSandboxPrivateKey,
    })
  }

  if (
    normalizeJsonForComparison(sanitized.WaffoPayMethods) !==
    normalizeJsonForComparison(initial.WaffoPayMethods)
  ) {
    updates.push({ key: 'WaffoPayMethods', value: sanitized.WaffoPayMethods })
  }

  return updates
}

export function hasWaffoPancakeChanges(
  sanitized: ReturnType<typeof toPaymentSnapshot>,
  initial: ReturnType<typeof toPaymentSnapshot>,
  selection: WaffoPancakeBinding,
  savedBinding: WaffoPancakeBinding
) {
  return (
    sanitized.WaffoPancakeMerchantID !== initial.WaffoPancakeMerchantID ||
    sanitized.WaffoPancakePrivateKey.length > 0 ||
    sanitized.WaffoPancakeReturnURL !== initial.WaffoPancakeReturnURL ||
    selection.storeID !== savedBinding.storeID ||
    selection.productID !== savedBinding.productID
  )
}
