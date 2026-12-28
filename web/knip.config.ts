import type { KnipConfig } from 'knip'

const config: KnipConfig = {
  entry: [
    'src/main.tsx',
    'scripts/generate-hook-types.mjs',
    'src/i18n/static-keys.ts',
  ],
  ignore: ['src/components/ui/**'],
  // Bun's built-in TypeScript checker has no separate package.
  ignoreBinaries: ['check'],
}

export default config
