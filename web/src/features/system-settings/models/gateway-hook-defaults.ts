import type { GatewayHookDefaults } from './gateway-hook-section'

// The shapes a fresh install gets before the options arrive, listed once so
// the defaults and the page read the same values.
export const defaultGatewayHookSettings: GatewayHookDefaults = {
  'global.effort_tail_model_ids': '[]',
  'global.text_tool_call_recovery': '{"enabled":false,"all_channels":true}',
  'global.hookjs': '{"fields":[]}',
  'general_setting.stream_repeat_detection': false,
  'websearch_setting.local_fetch_user_agent': '',
}
