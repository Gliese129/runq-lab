import { api, type RequestOptions } from './client'
import type { ExperimentView, JobResultsResponse } from '@/types/api'
import type { JobCurves, JobDefaultViews } from '@/types/views'

const one = (id: string) => `/experiments/${encodeURIComponent(id)}`

/** Tables (ex-…): the static ablation table, and the data of the flow run
 *  it shows. */
export const tablesApi = {
  list: (project: string, opts?: RequestOptions) =>
    api.getList<ExperimentView>(`/experiments?project=${encodeURIComponent(project)}`, opts),
  get: (id: string, opts?: RequestOptions) => api.get<ExperimentView>(one(id), opts),

  /** Which flow run the table shows ("" = the latest). */
  select: (id: string, flowRun: string) => api.put(`${one(id)}/selected`, { flow_run: flowRun }, { silent: true }),

  /** Default views, one per result table. */
  defaultViews: (id: string) => api.get<JobDefaultViews>(`${one(id)}/view`, { silent: true }),
  defaultViewText: (id: string, name: string, format: 'latex' | 'markdown' | 'csv') =>
    api.get<string>(`${one(id)}/view?format=${format}&name=${encodeURIComponent(name)}`, { silent: true, responseType: 'text' }),

  /** Every runq.log curve of the cells, and the project's pins. */
  curves: (id: string) => api.get<JobCurves>(`${one(id)}/curves`, { silent: true }),
  setCurvePins: (id: string, keys: string[]) => api.put<{ pins: string[] }>(`${one(id)}/curve-pins`, { keys }),

  metricKeys: async (id: string) =>
    (await api.get<{ keys: string[] }>(`${one(id)}/metrics`, { silent: true })).keys ?? [],
  results: (id: string, opts?: RequestOptions) => api.get<JobResultsResponse>(`${one(id)}/results`, opts),
}
