import { api, type RequestOptions } from './client'
import type {
  DraftResult, FlowRunActivity, FlowRunDetail, FlowRunSummary, MessageResponse, RefreshReceipt, SearchResult,
} from '@/types/api'

const one = (id: string) => `/flow-runs/${encodeURIComponent(id)}`

export const flowRunsApi = {
  /** Recent history plus every live flow run, with the live graphs. */
  list: (opts?: RequestOptions) => api.getList<FlowRunSummary>('/flow-runs?steps=live&limit=1000&include_active=1', opts),

  /** A project's flow runs; live ones and each flow's latest carry the
   *  graph. Unlike the global list it also answers for an archived project. */
  listByProject: (project: string, opts?: RequestOptions) =>
    api.getList<FlowRunSummary>(`/flow-runs?steps=1&limit=1000&include_active=1&project=${encodeURIComponent(project)}`, opts),

  listArchived: (project: string, page = 1) =>
    api.getEnvelope<FlowRunSummary>(`/flow-runs?archived=true&project=${encodeURIComponent(project)}&limit=25&offset=${(page - 1) * 25}`),

  get: (id: string, opts?: RequestOptions) => api.get<FlowRunDetail>(one(id), opts),

  /** Cancel the graph. Runs another flow run needs go on unless `shared`. */
  kill: (id: string, shared = false) => api.post(`${one(id)}/kill${shared ? '?shared=stop' : ''}`),
  archive: (id: string) => api.post<MessageResponse>(`${one(id)}/archive`, {}),
  unarchive: (id: string) => api.post<MessageResponse>(`${one(id)}/unarchive`, {}),

  /** Force a reconcile; the receipt says whether it actually happened. */
  refresh: (id: string) => api.post<RefreshReceipt>(`${one(id)}/refresh`),

  /** A draft that runs the flow again: failed runs by default, `runs` more
   *  of them, `all` every one. Nothing runs until the draft is submitted. */
  rerun: (id: string, what: { runs?: string[]; all?: boolean } = {}) =>
    api.post<DraftResult>(`${one(id)}/rerun`, what, { silent: true }),

  activity: (id: string) => api.get<FlowRunActivity>(`${one(id)}/activity`, { silent: true }),
}

export const searchApi = {
  find: (q: string, opts?: RequestOptions) =>
    api.get<SearchResult>(`/search?q=${encodeURIComponent(q)}&limit=12`, { silent: true, ...opts }),
  /** Within one project: enough to filter its page. */
  inProject: (project: string, q: string, opts?: RequestOptions) =>
    api.get<SearchResult>(`/search?q=${encodeURIComponent(q)}&project=${encodeURIComponent(project)}&limit=100`, { silent: true, ...opts }),
}
