import { computed, toValue, type MaybeRefOrGetter } from 'vue'
import { useQuery } from '@tanstack/vue-query'
import { draftsApi } from '@/apis/drafts'
import { sectionsApi } from '@/apis/sections'
import { qk } from './keys'

/** One draft, by the URL `runq draft` printed. Read once: asking again
 *  would keep it alive for as long as a forgotten tab stays open. */
export function useDraftQuery(id: MaybeRefOrGetter<string>) {
  return useQuery({
    queryKey: computed(() => qk.draft(toValue(id))),
    queryFn: () => draftsApi.get(toValue(id)),
    enabled: computed(() => !!toValue(id)),
    staleTime: Infinity,
    refetchInterval: false,
    refetchOnWindowFocus: false,
  })
}

export function useSectionsQuery(project: MaybeRefOrGetter<string>) {
  return useQuery({
    queryKey: computed(() => qk.sections(toValue(project))),
    queryFn: () => sectionsApi.list(toValue(project)),
    enabled: computed(() => !!toValue(project)),
    refetchInterval: 15_000,
  })
}
