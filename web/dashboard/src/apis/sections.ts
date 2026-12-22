import { api } from './client'
import type { Section } from '@/types/api'

const proj = (p: string) => `/projects/${encodeURIComponent(p)}`

export const sectionsApi = {
  list: async (project: string) =>
    (await api.get<{ sections: Section[] }>(`${proj(project)}/sections`, { silent: true })).sections ?? [],
  create: (project: string, name: string) => api.post<Section>(`${proj(project)}/sections`, { name }),
  /** Sets the tab order: every section but unsorted (which stays first). */
  order: (project: string, names: string[]) => api.put<{ ok: boolean }>(`${proj(project)}/sections/order`, { names }),
  /** Files a flow under another section of its project ("unsorted" clears it). */
  moveFlow: (project: string, from: string, flow: string, to: string) =>
    api.post<{ flow: string; section: string }>(`${proj(project)}/flows/move`, { from, flow, to }, { silent: true }),
}
