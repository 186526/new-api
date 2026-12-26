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
// The channel form is split by responsibility: the field shape and its
// per-group rules in `channel-form-fields` and `channel-form-<group>`, the
// defaults and schema in `channel-form-schema`, and the payload builders in
// `channel-form-settings`, `channel-form-transform` and `channel-form-payload`.
// This module keeps the import path and the export names its callers use.
export {
  formatGroups,
  formatModels,
  parseGroups,
  parseModels,
  validateJSON,
  validateModelMapping,
} from './channel-form-parsers'
export {
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
} from './channel-form-payload'
export {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  createChannelFormSchema,
  type ChannelFormValues,
} from './channel-form-schema'
export { baseChannelFormSchema as routingFormSchema } from './channel-form-fields'
export { buildSettingJSON } from './channel-form-settings'
export { transformChannelToFormDefaults } from './channel-form-transform'
export {
  HTTP_PROTOCOL_AUTO,
  HTTP_PROTOCOL_HTTP1,
  MAX_HTTP2_CONNECTION_SHARDS,
  MAX_RESPONSE_HEADER_TIMEOUT_SECONDS,
  normalizeHttp2ConnectionShards,
  normalizeHttpProtocol,
  readAntigravityImpersonationLevel,
  readChannelImageLimit,
  readMistralAffinityMode,
  readMistralBillingLedger,
  readOptionalAmount,
  readOptionalInteger,
  readWebSearchProvider,
  type AntigravityImpersonationLevel,
  type MistralAffinityMode,
  type MistralBillingLedger,
  type WebSearchProvider,
} from './channel-form-values'
