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
import type { ToolsFormValues } from '../lib/tools-request'
import { ToolsWorkbench } from './tools/tools-workbench'

/**
 * The Tools panel of the console playground.
 *
 * The dashboard session authenticates every request, so the panel needs neither
 * the signed-in user's id nor an API key; `userId` stays in the signature
 * because the playground shell passes it alongside the other panels.
 *
 * `fixedChannelId` belongs to the channel-admin debugger, which keeps its own
 * key-based path in `features/tools-api/components/ChannelToolDebugger.tsx`.
 * The console playground never reaches through it.
 */
export function PlaygroundTools(props: {
  userId: number
  endpoint: ToolsFormValues['endpoint']
  group: string
  model?: string
}) {
  return (
    <ToolsWorkbench
      endpoint={props.endpoint}
      group={props.group}
      model={props.model}
    />
  )
}
