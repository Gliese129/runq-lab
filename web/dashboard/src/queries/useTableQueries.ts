import { computed, toValue, type MaybeRefOrGetter } from 'vue'
import { useQuery } from '@tanstack/vue-query'
import { tablesApi } from '@/apis/tables'
import { qk } from './keys'

/** A project's tables (headers with cell counts). */
export function useTablesQuery(project: MaybeRefOrGetter<string>) {
  return useQuery({
    queryKey: computed(() => qk.tables(toValue(project))),
    queryFn: ({ signal }) => tablesApi.list(toValue(project), { silent: true, signal }),
    enabled: computed(() => !!toValue(project)),
    staleTime: 10_000,
    refetchInterval: 15_000,
  })
}

/** A table: its cells and the flow runs that wrote into it. It only changes
 *  when something is submitted, so it is not polled. */
export function useTableQuery(id: MaybeRefOrGetter<string>) {
  return useQuery({
    queryKey: computed(() => qk.table(toValue(id))),
    queryFn: ({ signal }) => tablesApi.get(toValue(id), { silent: true, signal }),
    enabled: computed(() => !!toValue(id)),
    staleTime: 10_000,
  })
}

/** Reads of the table's data run while their tab shows, and follow the runs
 *  that are still writing. */
function dataQuery<T>(key: (id: string) => readonly unknown[], read: (id: string) => Promise<T>, pollMs: number) {
  return (id: MaybeRefOrGetter<string>, enabled: MaybeRefOrGetter<boolean>, live: MaybeRefOrGetter<boolean>) => useQuery({
    queryKey: computed(() => key(toValue(id))),
    queryFn: () => read(toValue(id)),
    enabled: computed(() => toValue(enabled)),
    refetchInterval: computed(() => (toValue(live) ? pollMs : false)),
  })
}
export const useTableResultsQuery = dataQuery(qk.results, (id) => tablesApi.results(id, { silent: true }), 10_000)
export const useTableDefaultViewsQuery = dataQuery(qk.defaultViews, tablesApi.defaultViews, 30_000)
export const useTableCurvesQuery = dataQuery(qk.curves, tablesApi.curves, 30_000)
export const useMetricKeysQuery = dataQuery(qk.metricKeys, tablesApi.metricKeys, 30_000)
