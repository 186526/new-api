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
import { spawn } from 'node:child_process'
import {
  existsSync,
  readdirSync,
  readFileSync,
  statSync,
  utimesSync,
  writeFileSync,
} from 'node:fs'
import { dirname, join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const mode = process.argv[2]

if (mode !== '--check' && mode !== '--write') {
  console.error(
    'Usage: node scripts/format-with-protected-headers.mjs --check|--write'
  )
  process.exit(2)
}

// The tree to format is the one holding this script, so the script does the
// same work whether it is started from web/ or from the repository root, and
// it never depends on the caller's PATH: oxfmt comes from this tree's own
// install, the same way `bun run format` resolves it.
const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const oxfmtBin = join(
  root,
  'node_modules',
  '.bin',
  process.platform === 'win32' ? 'oxfmt.cmd' : 'oxfmt'
)
const checkMode = mode === '--check'
const signalExitCodes = { SIGHUP: 129, SIGINT: 130, SIGTERM: 143 }
// Windows caps a command line near 8 KiB; other platforms allow far more than
// this tree needs. Chunking keeps one invocation within the platform's cap.
const argumentBudget = process.platform === 'win32' ? 6000 : 60000
const excludedDirs = new Set([
  '.git',
  '.tanstack',
  'build',
  'coverage',
  'dist',
  'node_modules',
])
const headerExtensions = new Set([
  '.cjs',
  '.cts',
  '.js',
  '.jsx',
  '.mjs',
  '.mts',
  '.ts',
  '.tsx',
])
const protectedHeaderPattern =
  /^\/\*\nCopyright \(C\)[\s\S]*?QuantumNous[\s\S]*?\*\/\n+/

function extensionOf(path) {
  const index = path.lastIndexOf('.')
  return index === -1 ? '' : path.slice(index)
}

function walk(dir, files = []) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.isDirectory()) {
      if (!excludedDirs.has(entry.name)) {
        walk(join(dir, entry.name), files)
      }
      continue
    }

    if (entry.isFile()) {
      files.push(join(dir, entry.name))
    }
  }

  return files
}

function snapshotFiles(files) {
  const snapshot = new Map()

  for (const file of files) {
    const stats = statSync(file)
    snapshot.set(file, {
      content: readFileSync(file),
      atimeMs: stats.atimeMs,
      mtimeMs: stats.mtimeMs,
    })
  }

  return snapshot
}

function restoreTimestamps(file, original) {
  if (statSync(file).mtimeMs === original.mtimeMs) {
    return
  }

  utimesSync(file, original.atimeMs / 1000, original.mtimeMs / 1000)
}

// Lifting the AGPL header off a file rewrites it even when the body is already
// formatted, so a file can come back byte-identical with a fresh mtime. Copying
// the timestamps back keeps the working tree quiet. A file whose content really
// changed keeps the mtime oxfmt gave it, and in check mode gets its original
// bytes back, so a check never leaves the tree rewritten.
function settleSnapshot(snapshot) {
  for (const [file, original] of snapshot) {
    if (readFileSync(file).equals(original.content)) {
      restoreTimestamps(file, original)
      continue
    }

    if (checkMode) {
      writeFileSync(file, original.content)
      restoreTimestamps(file, original)
    }
  }
}

function stripProtectedHeaders(files) {
  const headers = new Map()

  for (const file of files) {
    if (!headerExtensions.has(extensionOf(file))) {
      continue
    }

    const content = readFileSync(file, 'utf8')
    const match = content.match(protectedHeaderPattern)
    if (!match) {
      continue
    }

    headers.set(file, match[0])
    writeFileSync(file, content.slice(match[0].length))
  }

  return headers
}

function restoreProtectedHeaders(headers) {
  for (const [file, header] of headers) {
    const content = readFileSync(file, 'utf8').replace(/^\n+/, '')
    if (!content.startsWith(header)) {
      writeFileSync(file, header + content)
    }
  }
}

// Reported against the caller's directory, so a run from the repository root
// and a run from web/ name the same file differently but unambiguously.
function listChangedFiles(before) {
  const changed = []

  for (const [file, original] of before) {
    if (!readFileSync(file).equals(original.content)) {
      changed.push(relative(process.cwd(), file).split('\\').join('/'))
    }
  }

  return changed
}

// oxfmt applies its own `ignorePatterns` and `.gitignore` on top of whatever it
// is given, but it never formats a file outside the paths it is handed. Passing
// the walked files is what keeps its reach and the snapshot identical: every
// file it can rewrite is one this script already saved.
function batchArguments(files) {
  const batches = []
  let batch = []
  let length = 0

  for (const file of files) {
    const path = relative(root, file).split('\\').join('/')
    if (batch.length > 0 && length + path.length + 3 > argumentBudget) {
      batches.push(batch)
      batch = []
      length = 0
    }

    batch.push(path)
    length += path.length + 3
  }

  if (batch.length > 0) {
    batches.push(batch)
  }

  return batches
}

function describeFailure(result) {
  if (result.error) {
    return {
      hint: 'Install the frontend dependencies with `bun install` in web/ and retry.',
      message: `Cannot run oxfmt at ${oxfmtBin}: ${result.error.message}`,
    }
  }

  return { message: `oxfmt terminated by ${result.signal}` }
}

// An asynchronous spawn is what makes the signal handlers below usable: oxfmt
// runs for seconds, and while a synchronous spawn blocks, Node cannot deliver a
// signal at all, so an interrupt would be ignored and the stripped headers
// would stay stripped.
function runOxfmtBatch(batch, onChild) {
  return new Promise((resolve) => {
    const child = spawn(
      oxfmtBin,
      [
        '-c',
        '.oxfmtrc.json',
        '--ignore-path',
        '.gitignore',
        '--no-error-on-unmatched-pattern',
        '--write',
        ...batch,
      ],
      {
        cwd: root,
        shell: process.platform === 'win32',
        stdio: 'inherit',
      }
    )

    onChild(child)
    child.on('error', (error) => resolve({ error }))
    child.on('close', (status, signal) => resolve({ status, signal }))
  })
}

function missingOxfmtMessage() {
  return [
    `Cannot run oxfmt at ${oxfmtBin}.`,
    'Install the frontend dependencies with `bun install` in web/ and retry.',
  ].join('\n')
}

// A missing binary is the failure this script exists to shout about: without the
// check the run still stops at the spawn error, but the pre-flight check names
// the expected path before any file is rewritten.
if (!existsSync(oxfmtBin)) {
  console.error(missingOxfmtMessage())
  process.exit(2)
}

const files = walk(root).filter(
  (file) => statSync(file).size < 10 * 1024 * 1024
)
const before = snapshotFiles(files)
let headers = new Map()
let exitCode = 0
let cleanedUp = false
let activeChild = null
let interruptedBy = null

// Formatting lifts the AGPL header off every source file while oxfmt runs, so
// an abort must put the tree back before the process dies. The same restoration
// runs at the end of a completed run, so an interrupt and a normal exit leave
// the tree in one defined state. It is idempotent: a second signal, or one that
// arrives after a completed run, must not restore anything twice.
function cleanup() {
  if (cleanedUp) {
    return
  }

  cleanedUp = true
  restoreProtectedHeaders(headers)
  settleSnapshot(before)
}

// Every signal gets this handler for the whole life of the process. Registering
// with `once` would leave the second signal to Node's default action, which
// terminates at the next await boundary — normally inside the child's `close`,
// before the headers are back. The handler therefore only records the
// interruption and stops oxfmt: it never restores or exits itself, so a signal
// can never land in the middle of a restore and leave it half done. The single
// exit point below runs after cleanup, and cleanup is reentrancy-guarded.
//
// Holding the handler open for good also takes away Ctrl-C's ability to kill a
// wedged run, so a repeat signal escalates to SIGKILL on a child that is still
// alive. Without that, a child ignoring the polite signal would keep the process
// from ever reaching its restore.
for (const signal of Object.keys(signalExitCodes)) {
  process.on(signal, () => {
    if (interruptedBy) {
      activeChild?.kill('SIGKILL')
      return
    }

    interruptedBy = signal
    activeChild?.kill(signal)
  })
}

try {
  headers = stripProtectedHeaders(files)

  const failures = []
  for (const batch of batchArguments(files)) {
    if (interruptedBy) {
      break
    }

    const result = await runOxfmtBatch(batch, (child) => {
      activeChild = child
    })
    activeChild = null

    if (interruptedBy) {
      break
    }

    if (result.error || result.status === null) {
      failures.push(describeFailure(result))
      break
    }

    if (result.status !== 0) {
      failures.push({ message: `oxfmt exited with status ${result.status}` })
    }
  }

  restoreProtectedHeaders(headers)

  if (interruptedBy) {
    exitCode = signalExitCodes[interruptedBy]
  } else if (failures.length > 0) {
    for (const failure of failures) {
      console.error(failure.message)
      if (failure.hint) {
        console.error(failure.hint)
      }
    }
    exitCode = 2
  } else if (checkMode) {
    const changed = listChangedFiles(before)
    if (changed.length > 0) {
      console.error('Format issues found in protected-header-safe check:')
      for (const file of changed) {
        console.error(file)
      }
      console.error('Run `bun run format` to rewrite them.')
      exitCode = 1
    }
  }
} finally {
  cleanup()
}

process.exit(exitCode)
