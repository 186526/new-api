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

import { Badge } from '@/components/ui/badge'

import { DocsCode } from './docs-code'
import { HookSection } from './hook-section'

const SAMPLE_GATEWAY_POLICY = `{
  "enabled": true,
  "replay": true,
  "replay_capture": true,
  "sample_percent": 1,
  "shadow_quota": 10000
}`

const SAMPLE_OFFLINE_JOB = `{
  "mode": "offline",
  "snapshot_ids": ["sample-id"]
}`

const SAMPLE_LIVE_JOB = `{
  "mode": "live",
  "snapshot_ids": ["turn-a", "turn-b"],
  "channel_ids": [11, 12],
  "warmup": true,
  "max_quota": 10000
}`

const SAMPLE_RECENT_SNAPSHOTS = `curl "$BASE/api/replays?limit=50" \\
  -b "$ADMIN_SESSION_COOKIE"`

const SAMPLE_RUN = `curl -X POST "$BASE/api/replays/runs" \\
  -b "$ADMIN_SESSION_COOKIE" \\
  -H "Content-Type: application/json" \\
  -d '{"mode":"offline","snapshot_ids":["sample-id"]}'`

const SAMPLE_BASELINE_BUILD = `go build -o /opt/new-api/replay-baseline ./service/replay/cmd/replay-baseline`

type StatusRow = {
  code: string
  meaningKey: string
  meaning: string
}

const STATUS_ROWS: StatusRow[] = [
  {
    code: '400',
    meaningKey: 'apiDocs.replay.status.400',
    meaning: 'A request parameter is invalid.',
  },
  {
    code: '403',
    meaningKey: 'apiDocs.replay.status.403',
    meaning: 'Replay is off, or your account lacks the permission.',
  },
  {
    code: '404',
    meaningKey: 'apiDocs.replay.status.404',
    meaning:
      'The snapshot or job does not exist. A record this process cannot decrypt returns 400 instead.',
  },
  {
    code: '409',
    meaningKey: 'apiDocs.replay.status.409',
    meaning:
      'A live job has no shared store, shadow_quota is not positive, max_quota exceeds shadow_quota, or the shared budget could not be reserved.',
  },
  {
    code: '429',
    meaningKey: 'apiDocs.replay.status.429',
    meaning: 'This management process already runs its two jobs.',
  },
  {
    code: '503',
    meaningKey: 'apiDocs.replay.status.503',
    meaning: 'Redis or snapshot storage is temporarily unavailable.',
  },
]

const TROUBLE_ROWS = [
  {
    symptomKey: 'apiDocs.replay.trouble.status400',
    symptom: '400 when a job starts',
    fixKey: 'apiDocs.replay.trouble.status400Fix',
    fix: 'Correct the job fields. An offline job takes mode and snapshot_ids only.',
  },
  {
    symptomKey: 'apiDocs.replay.trouble.status403',
    symptom: '403 on every call',
    fixKey: 'apiDocs.replay.trouble.status403Fix',
    fix: 'Turn Replay on in the Gateway policy JSON and sign in as an administrator on a management process.',
  },
  {
    symptomKey: 'apiDocs.replay.trouble.status404',
    symptom: '404 for a snapshot',
    fixKey: 'apiDocs.replay.trouble.status404Fix',
    fix: 'The snapshot expired or no longer exists. A record this process cannot decrypt returns 400 instead.',
  },
  {
    symptomKey: 'apiDocs.replay.trouble.status409',
    symptom: '409 when a live job starts',
    fixKey: 'apiDocs.replay.trouble.status409Fix',
    fix: 'Check the shared store and shadow_quota, lower max_quota if needed, then retry.',
  },
  {
    symptomKey: 'apiDocs.replay.trouble.status429',
    symptom: '429 when a job starts',
    fixKey: 'apiDocs.replay.trouble.status429Fix',
    fix: 'Wait for one of the two jobs in this management process to end, or retry the shared reserve.',
  },
  {
    symptomKey: 'apiDocs.replay.trouble.status503',
    symptom: '503 while loading snapshots or jobs',
    fixKey: 'apiDocs.replay.trouble.status503Fix',
    fix: 'Check Redis and that this process runs the management role.',
  },
  {
    symptomKey: 'apiDocs.replay.trouble.noBody',
    symptom: 'A snapshot has no body',
    fixKey: 'apiDocs.replay.trouble.noBodyFix',
    fix: 'The body is protected, fails redaction, exceeds 2 MiB, or belongs to an unsupported request path. Pick a snapshot that is not metadata only.',
  },
  {
    symptomKey: 'apiDocs.replay.trouble.channel',
    symptom: 'A channel is rejected',
    fixKey: 'apiDocs.replay.trouble.channelFix',
    fix: 'Check the channel is enabled, its models contain or map the recorded model, its key works, and its price ceiling is computable.',
  },
]

/**
 * The replay guide administrators read below the protocol sections. Every
 * statement is taken from `service/replay/` and the Playground workbench.
 */
export function ReplayGuide() {
  const { t } = useTranslation()

  return (
    <div className='flex min-w-0 scroll-mt-24 flex-col gap-10'>
      <header
        className='flex scroll-mt-24 flex-col gap-3 border-b pb-8 outline-none'
        id='replay'
        tabIndex={-1}
      >
        <div className='flex flex-wrap items-center gap-2'>
          <h2 className='text-xl font-semibold tracking-tight'>
            {t('apiDocs.replay.title', { defaultValue: 'Replay guide' })}
          </h2>
          <Badge variant='secondary'>
            {t('apiDocs.replay.badge', { defaultValue: 'Administrators' })}
          </Badge>
        </div>
        <p className='text-muted-foreground max-w-2xl text-sm leading-relaxed'>
          {t('apiDocs.replay.subtitle', {
            defaultValue:
              'Capture gateway requests, then compare them offline or send them to chosen channels.',
          })}
        </p>
      </header>

      <div className='flex flex-col gap-10 text-sm leading-relaxed'>
        <HookSection
          id='replay-capture'
          title={t('apiDocs.replay.capture.title', {
            defaultValue: 'Turn on snapshots',
          })}
        >
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.capture.path', {
              defaultValue:
                'Open Console → Admin → Request policies → Sessions and retries → Gateway policy JSON.',
            })}
          </p>
          <DocsCode
            title='gateway-policy.json'
            code={SAMPLE_GATEWAY_POLICY}
            copyLabel={t('apiDocs.replay.capture.copy', {
              defaultValue: 'Copy gateway policy',
            })}
          />
          <p className='text-muted-foreground'>
            {t(
              'Both enabled and replay must be true. When omitted, replay_capture follows replay.'
            )}{' '}
            {t(
              'Add replay_capture only after every backend is upgraded. Set it to false to pause capture while keeping history and budgeted jobs available.'
            )}
          </p>
          <p className='text-muted-foreground'>
            {t(
              'sample_percent defaults to 1%. At 0%, successful requests with or without warnings are skipped. Failures, retries, conversion errors and interrupted streams take priority while capture is on and space remains.'
            )}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.capture.session', {
              defaultValue:
                'Sampling divides an HMAC of the session into 100 buckets, so one conversation stays sampled or unsampled as a whole.',
            })}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.capture.budget', {
              defaultValue:
                'shadow_quota is the shared test budget for live jobs, in internal quota units, counted per UTC day.',
            })}
          </p>
        </HookSection>

        <HookSection
          id='replay-find'
          title={t('apiDocs.replay.find.title', {
            defaultValue: 'Find a snapshot',
          })}
        >
          <p className='text-muted-foreground'>
            {t(
              'After a successful save, other.admin_info.replay_id links the log to the snapshot in Playground.'
            )}
          </p>
          <DocsCode
            title='GET /api/replays'
            code={SAMPLE_RECENT_SNAPSHOTS}
            copyLabel={t('apiDocs.replay.find.copy', {
              defaultValue: 'Copy recent snapshots request',
            })}
          />
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.find.list', {
              defaultValue:
                'Send this with the signed-in administrator session. GET /api/replays returns the 50 most recent snapshots by default; limit takes 1 to 100. GET /api/replays/:id returns one snapshot.',
            })}
          </p>
        </HookSection>

        <HookSection
          id='replay-keep'
          title={t('apiDocs.replay.keep.title', {
            defaultValue: 'Retention and metadata-only snapshots',
          })}
        >
          <p className='text-muted-foreground'>
            {t(
              'Snapshots and reports expire within seven days. Protected, unsupported or unredactable bodies and bodies over 2 MiB leave only metadata.'
            )}
          </p>
          <p className='text-muted-foreground'>
            {t(
              'Split deployments require REPLAY_REDIS_CONN_STRING. If the replay store is full or unavailable, new snapshots are skipped. Only budgets and cancellation markers use the primary Redis.'
            )}
          </p>
        </HookSection>

        <HookSection
          id='replay-offline'
          title={t('apiDocs.replay.offline.title', {
            defaultValue: 'Offline comparison',
          })}
        >
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.offline.body', {
              defaultValue:
                'An offline job compares up to 8 snapshots with the current RelayKit. It contacts no channel and reserves no shadow_quota.',
            })}
          </p>
          <DocsCode
            title='offline-job.json'
            code={SAMPLE_OFFLINE_JOB}
            copyLabel={t('apiDocs.replay.offline.copy', {
              defaultValue: 'Copy offline job',
            })}
          />
          <DocsCode
            title='POST /api/replays/runs'
            code={SAMPLE_RUN}
            copyLabel={t('apiDocs.replay.offline.postCopy', {
              defaultValue: 'Copy offline request',
            })}
          />
        </HookSection>

        <HookSection
          id='replay-live'
          title={t('apiDocs.replay.live.title', {
            defaultValue: 'Replay on chosen channels',
          })}
        >
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.live.body', {
              defaultValue:
                'A live job accepts up to 8 snapshots and 4 enabled text channels, at most 16 snapshot-channel pairs. The first channel is the baseline, and a job stops after 2 minutes; each management process runs 2 jobs at once.',
            })}
          </p>
          <DocsCode
            title='live-job.json'
            code={SAMPLE_LIVE_JOB}
            copyLabel={t('apiDocs.replay.live.copy', {
              defaultValue: 'Copy live job',
            })}
          />
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.live.channel', {
              defaultValue:
                'The channel needs a text protocol the gateway can convert to, a public HTTPS address without redirects, an enabled key, and models that contain or map the recorded model.',
            })}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.live.session', {
              defaultValue:
                'Each probe carries a session derived from the job and the snapshot. Warm-up sends earlier turns from one recorded session and measures only the last turn; it does not inherit that recording’s channel affinity or prompt cache.',
            })}
          </p>
        </HookSection>

        <HookSection
          id='replay-budget'
          title={t('apiDocs.replay.budget.title', {
            defaultValue: 'Budget and upstream charges',
          })}
        >
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.budget.reserve', {
              defaultValue:
                'A live job needs Redis and a shadow_quota above 0. max_quota is in internal quota units; leave it out to hold up to the whole shadow_quota, and it cannot exceed shadow_quota.',
            })}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.budget.ceiling', {
              defaultValue:
                'Before each probe the gateway reserves a conservative price ceiling against the job and the shared shadow_quota of the UTC day. A reservation is never returned, so it counts as budget already held whether or not the probe completes.',
            })}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.budget.credential', {
              defaultValue:
                'A probe is a real request to the chosen channel, signed with that channel’s own upstream key. The gateway does not relay it for a user and does not charge the caller’s user quota.',
            })}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.budget.stop', {
              defaultValue:
                'Stopping a job prevents probes that have not started. Probes already sent keep their reservation and may still be charged upstream, so shadow_quota shows reserved budget, not a settled channel bill.',
            })}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.budget.probe', {
              defaultValue:
                'A probe sends at most 32 KiB and times out after 15 seconds.',
            })}
          </p>
        </HookSection>

        <HookSection
          id='replay-report'
          title={t('apiDocs.replay.report.title', {
            defaultValue: 'Read the report',
          })}
        >
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.report.body', {
              defaultValue:
                'The report shows structural conversion differences, status and terminal event, declared and called tools, cache fields, token counts and an estimated quota, plus TTFT min, P50, P95 and max beside the baseline for each channel. It does not show a channel bill.',
            })}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.report.endpoints', {
              defaultValue:
                'POST /api/replays/runs starts a job, GET /api/replays/runs/:id reads it, and DELETE /api/replays/runs/:id stops it.',
            })}
          </p>
        </HookSection>

        <HookSection
          id='replay-manual'
          title={t('apiDocs.replay.manual.title', {
            defaultValue: 'Send a snapshot by hand',
          })}
        >
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.manual.body', {
              defaultValue:
                'Manual loads the 50 most recent snapshots and preselects one when the URL carries a replay_id. A metadata-only snapshot cannot be edited or sent, and the body never enters the URL or browser storage.',
            })}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.manual.privacy', {
              defaultValue:
                'A manual send uses the signed-in administrator account and its quota, does not use shadow_quota, and takes an optional group and X-Playground-Channel header.',
            })}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.manual.routes', {
              defaultValue:
                'Manual sends go through /pg/chat/completions, /pg/responses, /pg/messages, or /pg/v1beta/models/{model}:generateContent, which also accepts :streamGenerateContent.',
            })}
          </p>
        </HookSection>

        <HookSection
          id='replay-baseline'
          title={t('apiDocs.replay.baseline.title', {
            defaultValue: 'Compare against an older RelayKit',
          })}
        >
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.baseline.body', {
              defaultValue:
                'Build service/replay/cmd/replay-baseline from the older RelayKit source on a trusted host, and point GATEWAY_REPLAY_BASELINE at its absolute path on every management process that runs offline jobs.',
            })}
          </p>
          <DocsCode
            title='replay-baseline'
            code={SAMPLE_BASELINE_BUILD}
            copyLabel={t('apiDocs.replay.baseline.copy', {
              defaultValue: 'Copy baseline build command',
            })}
          />
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.baseline.version', {
              defaultValue:
                'Set GATEWAY_REPLAY_BASELINE to that absolute path on every management process that runs offline jobs, then restart the process. The path must name a regular executable that other users cannot write.',
            })}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.baseline.requirement', {
              defaultValue:
                'The program is checked before each replay and stops after 15 seconds. Only the old upstream module and current fork module replay-baseline commands are accepted.',
            })}
          </p>
          <p className='text-muted-foreground'>
            {t('apiDocs.replay.baseline.secret', {
              defaultValue:
                'Every management and proxy node must share CRYPTO_SECRET. Changing the secret makes old snapshots unreadable. Multiple management nodes also need shared Redis for task state and the daily test budget.',
            })}
          </p>
        </HookSection>

        <HookSection
          id='replay-status'
          title={t('apiDocs.replay.status.title', {
            defaultValue: 'Response codes',
          })}
        >
          <div className='overflow-x-auto'>
            <table className='w-full text-sm'>
              <thead>
                <tr className='border-b'>
                  <th className='w-16 py-2 pe-4 text-start font-medium'>
                    {t('apiDocs.replay.status.code', {
                      defaultValue: 'Code',
                    })}
                  </th>
                  <th className='py-2 text-start font-medium'>
                    {t('apiDocs.replay.status.meaning', {
                      defaultValue: 'Meaning',
                    })}
                  </th>
                </tr>
              </thead>
              <tbody>
                {STATUS_ROWS.map((row) => (
                  <tr key={row.code} className='border-b last:border-0'>
                    <td className='py-2 pe-4 font-mono text-xs'>{row.code}</td>
                    <td className='text-muted-foreground py-2'>
                      {t(row.meaningKey, { defaultValue: row.meaning })}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </HookSection>

        <HookSection
          id='replay-trouble'
          title={t('apiDocs.replay.trouble.title', {
            defaultValue: 'Troubleshooting',
          })}
        >
          <div className='overflow-x-auto'>
            <table className='w-full text-sm'>
              <thead>
                <tr className='border-b'>
                  <th className='py-2 pe-4 text-start font-medium'>
                    {t('apiDocs.replay.trouble.symptom', {
                      defaultValue: 'Symptom',
                    })}
                  </th>
                  <th className='py-2 text-start font-medium'>
                    {t('apiDocs.replay.trouble.fix', {
                      defaultValue: 'Check',
                    })}
                  </th>
                </tr>
              </thead>
              <tbody>
                {TROUBLE_ROWS.map((row) => (
                  <tr key={row.symptomKey} className='border-b last:border-0'>
                    <td className='py-2 pe-4 align-top'>
                      {t(row.symptomKey, { defaultValue: row.symptom })}
                    </td>
                    <td className='text-muted-foreground py-2'>
                      {t(row.fixKey, { defaultValue: row.fix })}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </HookSection>
      </div>
    </div>
  )
}
