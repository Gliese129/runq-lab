import { api } from './client'
import type { DraftResult, DraftSubmitResult } from '@/types/api'

const path = (id: string) => `/drafts/${encodeURIComponent(id)}`

/** A draft is reached only by its URL: there is no list of drafts. */
export const draftsApi = {
  get: (id: string) => api.get<DraftResult>(path(id), { silent: true }),
  /** Change how it runs (shards per run, runs per scheduler job). A map
   *  replaces the draft's whole map; the rev must be the current one. */
  regroup: (id: string, rev: number, edit: { shards?: Record<string, number>; pack?: Record<string, number> }) =>
    api.put<DraftResult>(path(id), { rev, ...edit }, { silent: true }),
  submit: (id: string, rev: number) => api.post<DraftSubmitResult>(`${path(id)}/submit`, { rev }, { timeoutMs: 120_000, silent: true }),
  discard: (id: string) => api.del(path(id), { silent: true }),
}
