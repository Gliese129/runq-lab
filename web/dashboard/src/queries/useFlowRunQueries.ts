import { computed, toValue, type MaybeRefOrGetter } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { flowRunsApi } from '@/apis/flowRuns'
import { useCancelling } from '@/composables/useCancelling'
import { useConfigStore } from '@/stores/config'
import type { FlowRunDetail, FlowRunSummary } from '@/types/api'
import { qk } from './keys'

// Lists tolerate 5s; a graph being looked at follows its live runs at 3s.
// Poll-model targets reconcile server-side every ~30s — asking faster than
// the data source is login-node noise.
const LIST_POLL_MS = 5_000
const LIVE = new Set(['running', 'pending', 'paused'])

export const isLive = (fr: Pick<FlowRunSummary, 'status'>) => LIVE.has(fr.status)

/** Every visible flow run across projects (live ones with their graph). */
export function useFlowRunsQuery() {
  return useQuery({
    queryKey: qk.flowRuns,
    queryFn: ({ signal }) => flowRunsApi.list({ silent: true, signal }),
    refetchInterval: LIST_POLL_MS,
  })
}

/** One project's flow runs, each flow's latest with its graph. */
export function useProjectFlowRunsQuery(project: MaybeRefOrGetter<string>, poll: MaybeRefOrGetter<boolean> = true) {
  return useQuery({
    queryKey: computed(() => qk.projectFlowRuns(toValue(project))),
    queryFn: ({ signal }) => flowRunsApi.listByProject(toValue(project), { silent: true, signal }),
    enabled: computed(() => !!toValue(project)),
    refetchInterval: computed(() => (toValue(poll) ? LIST_POLL_MS : false)),
  })
}

export function useArchivedFlowRunsQuery(project: MaybeRefOrGetter<string>, open: MaybeRefOrGetter<boolean>, page: MaybeRefOrGetter<number>) {
  return useQuery({
    queryKey: computed(() => [...qk.flowRunsArchived, toValue(project), toValue(page)]),
    queryFn: () => flowRunsApi.listArchived(toValue(project), toValue(page)),
    enabled: computed(() => toValue(open)),
    staleTime: 60_000,
    refetchInterval: false,
  })
}

export function useFlowRunQuery(id: MaybeRefOrGetter<string>) {
  const config = useConfigStore()
  return useQuery({
    queryKey: computed(() => qk.flowRun(toValue(id))),
    queryFn: ({ signal }) => flowRunsApi.get(toValue(id), { silent: true, signal }),
    enabled: computed(() => !!toValue(id)),
    // A provisional terminal can still be corrected by reconciliation.
    refetchInterval: (q) => {
      const d = q.state.data
      if (!d) return false
      if (!isLive(d.flow_run)) return d.runs?.some(r => r.provisional) ? 30_000 : false
      const caps = d.capabilities ?? config.capabilitiesFor(d.flow_run.target)
      return caps.state_model === 'poll' ? 30_000 : 3_000
    },
  })
}

/** Cumulative log bytes per minute of each run: the log's density curve. */
export function useActivityQuery(id: MaybeRefOrGetter<string>, live: MaybeRefOrGetter<boolean>, enabled: MaybeRefOrGetter<boolean> = true) {
  return useQuery({
    queryKey: computed(() => qk.activity(toValue(id))),
    queryFn: () => flowRunsApi.activity(toValue(id)),
    enabled: computed(() => toValue(enabled) && !!toValue(id)),
    refetchInterval: computed(() => (toValue(live) ? 60_000 : false)),
    staleTime: 60_000,
  })
}

/** Mutations own their cache invalidation. */
export function useFlowRunActions() {
  const qc = useQueryClient()
  const { markRuns } = useCancelling()

  const refreshAll = (id: string) => {
    void qc.invalidateQueries({ queryKey: qk.flowRun(id) })
    void qc.invalidateQueries({ queryKey: qk.flowRuns })
    // what it wrote into a table, and the views that show it
    void qc.invalidateQueries({ queryKey: ['table'] })
    void qc.invalidateQueries({ queryKey: ['views'] })
  }

  const kill = useMutation({
    mutationFn: ({ id, shared }: { id: string; shared: boolean }) => flowRunsApi.kill(id, shared),
    onSuccess: (_d, { id, shared }) => {
      const d = qc.getQueryData<FlowRunDetail>(qk.flowRun(id))
      markRuns((d?.runs ?? []).filter((r) => r.status === 'running' && (shared || !r.shared_with?.length)).map((r) => r.id))
      refreshAll(id)
    },
  })
  const refresh = useMutation({
    mutationFn: (id: string) => flowRunsApi.refresh(id),
    onSuccess: (_d, id) => refreshAll(id),
  })
  const archive = useMutation({ mutationFn: (id: string) => flowRunsApi.archive(id), onSuccess: (_d, id) => refreshAll(id) })
  const unarchive = useMutation({ mutationFn: (id: string) => flowRunsApi.unarchive(id), onSuccess: (_d, id) => refreshAll(id) })
  return { kill, refresh, archive, unarchive }
}
