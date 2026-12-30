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
import {
  appendHookScriptField,
  readDocument,
  readHookScriptFields,
  updateHookScriptName,
} from './hookjs-setting'
import { lifecycleExamples, type Lifecycle } from './lifecycle-examples'

export type Binding = {
  hook_script_key: string
  hook_mode: 'enforce' | 'observe'
  hook_on_error: 'fallback_go' | 'reject'
}
export const defaultLimits = {
  admin_timeout_ms: 200,
  user_timeout_ms: 100,
  admin_memory_mib: 64,
  user_memory_mib: 16,
  input_bytes: 1048576,
  max_actions: 32,
  plugin_engine: 'quickjs_worker',
}
export type LifecycleSettings = {
  lifecycle?: Partial<Record<Lifecycle, Partial<Binding>>>
  runtime?: Partial<typeof defaultLimits>
}

export function bindingFor(raw: string, name: Lifecycle): Binding {
  return {
    hook_script_key: '',
    hook_mode: 'enforce',
    hook_on_error: 'fallback_go',
    ...readDocument(raw)?.lifecycle?.[name],
  }
}

export function bindHook(
  raw: string,
  name: Lifecycle,
  patch: Partial<Binding>
): string {
  const doc = readDocument(raw)
  if (!doc) return raw
  const binding = { ...bindingFor(raw, name), ...patch }
  return JSON.stringify(
    { ...doc, lifecycle: { ...doc.lifecycle, [name]: binding } },
    null,
    2
  )
}

export function addLifecycleScript(raw: string, name: Lifecycle): string {
  const taken = new Set(
    readHookScriptFields(raw).map((rule) => rule.key.trim())
  )
  let number = 1
  while (taken.has(`${name}-${number}`)) number++
  const key = `${name}-${number}`
  const added = appendHookScriptField(raw, {
    key,
    mode: name,
    path: '',
    script: lifecycleExamples[name].script,
  })
  return bindHook(added, name, { hook_script_key: key })
}

export function renameLifecycleScript(
  raw: string,
  name: Lifecycle,
  index: number,
  key: string
): string {
  const renamed = updateHookScriptName(raw, index, { key })
  return bindHook(renamed, name, { hook_script_key: key })
}
