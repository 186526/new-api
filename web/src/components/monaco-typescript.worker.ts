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
import { initialize } from 'monaco-editor/internal/common/initialize.js'
import { typescript } from 'monaco-editor/languages/features/typescript/lib/typescriptServices.js'
import { TypeScriptWorker } from 'monaco-editor/languages/features/typescript/tsWorker.js'

import { createHookRegistry } from './monaco-hook-types'

function scopeOf(file: unknown): string {
  if (typeof file !== 'string') return ''
  return /^file:\/\/\/hooks\/(global|user)\//.exec(file)?.[1] ?? ''
}

// Each scope has its own TS program so global declarations never merge with
// user declarations, even when both kinds of editor share one browser worker.
class ScriptWorker extends TypeScriptWorker {
  constructor(
    context: unknown,
    data: unknown,
    private readonly scope: string
  ) {
    super(context, data)
    if (scope) {
      this._languageService.dispose()
      this._languageService = typescript.createLanguageService(
        this,
        createHookRegistry(typescript)
      )
    }
  }

  override getScriptFileNames(): string[] {
    return super
      .getScriptFileNames()
      .filter((name) => scopeOf(name) === this.scope)
  }
}

function createWorker(context: unknown, data: unknown): object {
  const standard = new ScriptWorker(context, data, '')
  const services = new Map([['', standard]])
  let libraries: unknown
  return new Proxy(standard, {
    get(target, key) {
      if (key === 'updateExtraLibs') {
        return (libs: unknown) => {
          libraries = libs
          return Promise.all(
            [...services.values()].map((service) =>
              service.updateExtraLibs(libs)
            )
          )
        }
      }
      const method = Reflect.get(target, key)
      if (typeof method !== 'function') return method
      return (...args: unknown[]) => {
        const scope = scopeOf(args[0])
        let service = services.get(scope)
        if (!service) {
          service = new ScriptWorker(context, data, scope)
          if (libraries) void service.updateExtraLibs(libraries)
          services.set(scope, service)
        }
        return Reflect.apply(method, service, args)
      }
    },
  })
}

// The first message starts the bootstrap, the second supplies compiler options.
self.addEventListener('message', () => initialize(createWorker), { once: true })
