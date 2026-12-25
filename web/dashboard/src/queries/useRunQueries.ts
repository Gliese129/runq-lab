import { computed, toValue, type MaybeRefOrGetter } from 'vue'
import { useQuery, useQueryClient } from '@tanstack/vue-query'
import { runsApi } from '@/apis/runs'
import { useConfigStore } from '@/stores/config'
import type { FlowRunDetail, RunView } from '@/types/api'
import { qk } from './keys'

// `unknown` is active on purpose: the backend treats it as live work
// awaiting reconcile, so the page must keep asking until it settles.
const ACTIVE = new Set(['running', 'submitting', 'pending', 'unknown'])
export const isActiveRun = (r?: Pick<RunView, 'status'> | null) => !!r && ACTIVE.has(r.status)

/** A run's detail. First paint comes from the graph's copy of it (the page
 *  already shows it); the detail-only fields fill in when the answer lands. */
export function useRunQuery(id: MaybeRefOrGetter<string>, flowRunId?: MaybeRefOrGetter<string>) {
  const config = useConfigStore()
  const qc = useQueryClient()
  return useQuery({
    queryKey: computed(() => qk.run(toValue(id))),
    queryFn: ({ signal }) => runsApi.get(toValue(id), { silent: true, signal }),
    enabled: computed(() => !!toValue(id)),
    placeholderData: (): RunView | undefined => {
      const d = qc.getQueryData<FlowRunDetail>(qk.flowRun(flowRunId ? toValue(flowRunId) : ''))
      return [...(d?.runs ?? []), ...(d?.upstreams ?? [])].find((r) => r.id === toValue(id))
    },
    refetchInterval: (q) => {
      const r = q.state.data
      if (r?.provisional) return 30_000
      if (!isActiveRun(r)) return false
      return (r!.capabilities ?? config.capabilitiesFor(r!.target)).state_model === 'poll' ? 30_000 : 3_000
    },
  })
}

/** The drawn curves of a run; the target indexes the file, a second or so. */
export function useRunCurvesQuery(id: MaybeRefOrGetter<string>, keys: MaybeRefOrGetter<string[]>, active: MaybeRefOrGetter<boolean>) {
  const sorted = computed(() => [...toValue(keys)].sort())
  return useQuery({
    queryKey: computed(() => qk.runCurves(toValue(id), sorted.value)),
    queryFn: () => runsApi.curves(toValue(id), sorted.value),
    enabled: computed(() => sorted.value.length > 0),
    refetchInterval: computed(() => (toValue(active) ? 30_000 : false)),
  })
}

/** What it read: fixed at submit, so read once. */
export function useRunInputsQuery(id: MaybeRefOrGetter<string>, enabled: MaybeRefOrGetter<boolean>) {
  return useQuery({
    queryKey: computed(() => qk.runInputs(toValue(id))),
    queryFn: () => runsApi.inputs(toValue(id)),
    enabled: computed(() => toValue(enabled)),
    staleTime: Infinity,
  })
}
