import { api, API_BASE, type RequestOptions } from './client'
import type { InputView, LogPage, RunCurve, RunView } from '@/types/api'

/** Default page byte budget (mirrors logfile.DefaultBudgetBytes; server cap 1MB). */
export const DEFAULT_LOG_MAX_BYTES = 256 * 1024

export interface RunLogOptions {
  /** Byte offset into the raw log file. Ignored when `tail` is set. */
  offset?: number
  /** Page byte budget (default 256 KB, server cap 1 MB). */
  maxBytes?: number
  /** Open at the tail: size − max_bytes, aligned past the first newline. */
  tail?: boolean
  /** Ask for total_lines / start_line (archive first page). */
  countLines?: boolean
}

const one = (id: string) => `/runs/${encodeURIComponent(id)}`

export const runsApi = {
  get: (id: string, opts?: RequestOptions) => api.get<RunView>(one(id), opts),

  /** What it read and waited on, fixed at submit. */
  inputs: async (id: string) => (await api.get<{ inputs: InputView[] }>(`${one(id)}/inputs`, { silent: true })).inputs ?? [],

  log: (id: string, opts: RunLogOptions = {}) => {
    const params = new URLSearchParams()
    if (opts.tail) params.set('tail', '1')
    else if (opts.offset != null) params.set('offset', String(opts.offset))
    params.set('max_bytes', String(opts.maxBytes ?? DEFAULT_LOG_MAX_BYTES))
    if (opts.countLines) params.set('count_lines', '1')
    return api.get<LogPage>(`${one(id)}/log?${params}`, { silent: true })
  },

  logStream: (id: string, offset?: number, maxBytes?: number) => {
    const params = new URLSearchParams()
    if (offset != null) params.set('offset', String(offset))
    params.set('max_bytes', String(maxBytes ?? DEFAULT_LOG_MAX_BYTES))
    return new EventSource(`${API_BASE}${one(id)}/log/stream?${params}`)
  },

  /** The named curves, from the run's first step on. */
  curves: async (id: string, keys: string[]): Promise<RunCurve[]> =>
    (await api.get<{ curves: RunCurve[] }>(`${one(id)}/curves?${new URLSearchParams(keys.map((k) => ['key', k]))}`, { silent: true })).curves,
}
