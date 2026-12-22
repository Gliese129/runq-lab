import { computed } from 'vue'
import { useProjectStore } from '@/stores/projects'
import { useFlowRunsQuery } from '@/queries/useFlowRunQueries'
import { fallbackProjectColor, projectColors } from '@/utils/projectColor'
import { useAppearance } from '@/composables/useAppearance'

/** Project → colour over every known project (active and archived), in
 *  order of each project's first flow run — so neither archiving nor a new
 *  project repaints the ones you already recognise. */
export function useProjectColors() {
  const store = useProjectStore()
  const flowRuns = useFlowRunsQuery()
  const { palette } = useAppearance()
  const map = computed(() => {
    const first = new Map<string, number>()
    for (const f of flowRuns.data.value ?? []) {
      first.set(f.project, Math.min(first.get(f.project) ?? Infinity, f.created_at))
    }
    return projectColors([...store.list, ...store.archived].map((p) => p.name), first, palette.value)
  })
  return (name: string): string => map.value.get(name) ?? fallbackProjectColor(name, palette.value)
}
