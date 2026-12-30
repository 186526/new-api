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
import { useMemo } from 'react'

import { AdminHookScriptsSection } from '../hooks/components/admin-hook-scripts-section'
import { createSectionRegistry } from '../utils/section-registry'
import { ChannelHealthSection } from './channel-health-section'
import type { RequestPolicySettings } from './defaults'
import { ImageCompressionSection } from './image-compression-section'
import { readImageCompressionSettings } from './image-compression-settings'
import { RedactionGuardrailsSection } from './redaction-guardrails-section'
import { RequestChecksSection } from './request-checks-section'
import { RoutingPolicySection } from './routing-section'

function ImageCompressionPolicy(props: { settings: RequestPolicySettings }) {
  const values = useMemo(
    () => readImageCompressionSettings(props.settings),
    [props.settings]
  )
  return (
    <>
      <ImageCompressionSection
        defaultValues={values}
        passthrough={props.settings['global.pass_through_request_enabled']}
      />
      <AdminHookScriptsSection
        defaultValues={{ 'global.hookjs': props.settings['global.hookjs'] }}
        events={['imageCompression', 'imageEviction', 'media']}
      />
    </>
  )
}

const POLICY_SECTIONS = [
  {
    id: 'filtering',
    titleKey: 'Request checks',
    build: (settings: RequestPolicySettings) => (
      <>
        <RequestChecksSection
          defaultValues={{
            CheckSensitiveEnabled: settings.CheckSensitiveEnabled,
            CheckSensitiveOnPromptEnabled:
              settings.CheckSensitiveOnPromptEnabled,
            SensitiveWords: settings.SensitiveWords,
          }}
        />
        <RedactionGuardrailsSection
          enabled={settings['redaction_setting.enabled']}
          maxCustomRules={
            settings['redaction_setting.max_custom_rules_per_key']
          }
          allowResponseRestore={
            settings['redaction_setting.allow_response_restore']
          }
        />
      </>
    ),
  },
  {
    id: 'image-compression',
    titleKey: 'Image compression',
    build: (settings: RequestPolicySettings) => (
      <ImageCompressionPolicy settings={settings} />
    ),
  },
  {
    id: 'routing',
    titleKey: 'Sessions and retries',
    build: () => <RoutingPolicySection />,
  },
  {
    id: 'health',
    titleKey: 'Channel health',
    build: (settings: RequestPolicySettings) => (
      <ChannelHealthSection defaultValues={settings} />
    ),
  },
] as const

type PolicySectionId = (typeof POLICY_SECTIONS)[number]['id']
const registry = createSectionRegistry<PolicySectionId, RequestPolicySettings>({
  sections: POLICY_SECTIONS,
  defaultSection: 'routing',
  basePath: '/system-settings/request-policies',
  urlStyle: 'path',
})
export const POLICY_SECTION_IDS = registry.sectionIds
export const getPolicySectionNavItems = registry.getSectionNavItems
export const getPolicySectionContent = registry.getSectionContent
export const getPolicySectionMeta = registry.getSectionMeta
