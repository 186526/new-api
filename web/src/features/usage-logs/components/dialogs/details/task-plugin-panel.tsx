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
import { useTranslation } from 'react-i18next'

import type { LogOtherData } from '../../../types'
import { PluginAuthorLink } from '../../plugin-author-link'
import { DetailRow, DetailSection } from '../log-detail-layout'

// Task plugin metadata and the root-only runtime diagnostics
export function TaskPluginPanel(props: {
  other: LogOtherData | null
  isAdmin: boolean
  isRoot: boolean
}) {
  const { t } = useTranslation()
  const taskPlugin = props.isAdmin
    ? props.other?.admin_info?.task_plugin
    : undefined
  const rootInfo = props.other?.root_info

  return (
    <>
      {taskPlugin ? (
        <DetailSection label={t('Task Plugin')}>
          <DetailRow label={t('Plugin key')} value={taskPlugin.key} mono />
          <DetailRow label={t('Name')} value={taskPlugin.name} />
          {taskPlugin.version ? (
            <DetailRow label={t('Version')} value={taskPlugin.version} mono />
          ) : null}
          {taskPlugin.author ? (
            <DetailRow
              label={t('Plugin author')}
              value={<PluginAuthorLink author={taskPlugin.author} showUrl />}
            />
          ) : null}
        </DetailSection>
      ) : null}

      {props.isRoot && rootInfo ? (
        <DetailSection label={t('Root Diagnostics')}>
          {rootInfo.task_plugin ? (
            <>
              <DetailRow
                label={t('API Version')}
                value={String(rootInfo.task_plugin.api_version)}
                mono
              />
              <DetailRow
                label={t('Plugin Generation')}
                value={String(rootInfo.task_plugin.generation)}
                mono
              />
            </>
          ) : null}
          {rootInfo.upstream_task_id ? (
            <DetailRow
              label={t('Upstream Task ID')}
              value={rootInfo.upstream_task_id}
              mono
            />
          ) : null}
          {rootInfo.node_name ? (
            <DetailRow label={t('Node Name')} value={rootInfo.node_name} mono />
          ) : null}
        </DetailSection>
      ) : null}
    </>
  )
}
