import { describe, expect, it } from 'vitest'
import { targetRows } from './targetsView'
import type { HealthResponse, FlowRunSummary, TargetConfig } from '@/types/api'

const targets: TargetConfig[] = [
  { name: 'tsubame', scheduler: 'tsubame', ssh: { host: 'tsubame1', user: 'me' }, max_inflight: 4, remote_cli: true, submit_template: 'qsub {{run_sh}}', kill_template: 'qdel {{ext_id}}' },
  { name: 'ar9094', scheduler: 'tsubame', ssh: { host: 'tsubame1', user: 'me' } },
  { name: 'local' },
]
const health = {
  version: 'v', uptime_seconds: 1, target_state: 'configured',
  targets: [{ name: 'ar9094', reachable: false, last_checked: 50, last_error: 'i/o timeout' }],
  forwards: { tsubame: { state: 'up', since: 100 } },
} as HealthResponse
const jobs = [
  { id: 'jb1', target: 'tsubame', status: 'running' },
  { id: 'jb2', target: 'tsubame', status: 'done' },
  { id: 'jb3', target: 'ar9094', status: 'pending' },
] as FlowRunSummary[]

describe('targetRows', () => {
  const rows = targetRows(targets, health, jobs, 'tsubame')

  it('joins config, connection and job counts', () => {
    expect(rows[0]).toMatchObject({
      name: 'tsubame', isDefault: true, kind: 'tsubame', endpoint: 'me@tsubame1', maxInflight: 4,
      connection: 'up', since: 100, running: 1, pending: 0, jobs: 2,
    })
    expect(rows[0].templates.map(t => t.label)).toEqual(['submit_template', 'kill_template'])
  })

  it('falls back to passive reachability without a forward', () => {
    expect(rows[1]).toMatchObject({ connection: 'unreachable', since: 50, lastError: 'i/o timeout', pending: 1 })
  })

  it('labels a local executor and unknown contact', () => {
    expect(rows[2]).toMatchObject({ kind: 'runqd', endpoint: '', connection: 'unknown', jobs: 0 })
  })
})

it('keeps SSH contact independent from a failed reverse tunnel and exposes diagnostics', () => {
  const state = {
    ...health,
    targets: [{ name: 'tsubame', reachable: true, last_checked: 200 }],
    forwards: { tsubame: {
      state: 'reconnecting', since: 100, attempts: 32,
      phase: 'socket_probe', reason: 'socket_conflict', last_error: 'socket is already serving',
      next_retry_at: 210, debug_command: 'ssh -vvv -o BatchMode=yes fixture true',
    } },
  } as HealthResponse
  const row = targetRows(targets, state, jobs, 'tsubame')[0]
  expect(row.connection).toBe('reconnecting')
  expect(row.sshObservation).toEqual({ reachable: true, checked: 200 })
  expect(row.forward).toMatchObject({ attempts: 32, reason: 'socket_conflict', next_retry_at: 210 })
  expect(row.lastError).toBe('socket is already serving')
})
