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
export type HookTemplate = {
  name: string
  render: () => string
}

// Each snippet is a complete function the gateway accepts on its own, so a
// rule that starts from a template passes the script check before it is
// edited.
export const hookTemplates: HookTemplate[] = [
  {
    name: 'requestHook',
    render: () => `function requestHook(input) {
  return { action: 'pass' }
}`,
  },
  {
    name: 'responseHook',
    render: () => `function responseHook(input) {
  return { action: 'pass' }
}`,
  },
  {
    name: 'redactHook',
    render: () => `function redactHook(input) {
  return { matches: [] }
}`,
  },
  {
    name: 'observe-annotate',
    render: () => `function responseHook(input) {
  if (input.kind !== 'observe') return { action: 'pass' }
  return { action: 'annotate', note: input.observe.finish_reason ?? '' }
}`,
  },
]
