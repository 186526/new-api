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
import { execFileSync } from 'node:child_process'
import { copyFileSync, readFileSync, writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

process.chdir(fileURLToPath(new URL('..', import.meta.url)))
const template = readFileSync('scripts/hook-types.d.ts.in', 'utf8')
for (const scope of ['global', 'user']) {
  const publicFile = `public/hookjs/types.${scope}.d.ts`
  const declaration = template.replaceAll(
    /^\/\/ @(global|user)\n([\s\S]*?)^\/\/ @end\n/gm,
    (_, role, body) => (role === scope ? body : '')
  )
  writeFileSync(publicFile, declaration)
  execFileSync('node_modules/.bin/oxfmt', ['--write', publicFile], {
    timeout: 30000,
  })
  const file = scope === 'global' ? 'types.d.ts' : 'types.user.d.ts'
  copyFileSync(publicFile, `../controller/${file}`)
  if (scope === 'global') copyFileSync(publicFile, 'public/hookjs/types.d.ts')
}
