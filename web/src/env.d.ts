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
/// <reference types="@rsbuild/core/types" />

declare module '@visactor/react-vchart' {
  export const VChart: React.ComponentType<Record<string, unknown>>
}

declare module 'monaco-editor/editor/editor.worker.js'
declare module 'monaco-editor/languages/features/json/json.worker.js'

// Monaco ships these worker exports as JavaScript without a declaration file.
declare module 'monaco-editor/internal/common/initialize.js' {
  export function initialize(
    create: (context: unknown, data: unknown) => object
  ): void
}
declare module 'monaco-editor/languages/features/typescript/lib/typescriptServices.js' {
  export const typescript: typeof import('typescript')
}
declare module 'monaco-editor/languages/features/typescript/tsWorker.js' {
  import type * as TS from 'typescript'

  export class TypeScriptWorker implements TS.LanguageServiceHost {
    constructor(context: unknown, data: unknown)
    protected _languageService: TS.LanguageService
    getCompilationSettings(): TS.CompilerOptions
    getCurrentDirectory(): string
    getDefaultLibFileName(options: TS.CompilerOptions): string
    getScriptFileNames(): string[]
    getScriptVersion(fileName: string): string
    getScriptSnapshot(fileName: string): TS.IScriptSnapshot | undefined
    readFile(path: string): string | undefined
    fileExists(path: string): boolean
    updateExtraLibs(libs: unknown): Promise<void>
  }
}
