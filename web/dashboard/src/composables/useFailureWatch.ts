import { ref, watch, type Ref } from 'vue'
import i18n from '@/plugins/i18n'
import type { FlowRunSummary, RunView } from '@/types/api'

// A failure is the one arrival worth interrupting for: the run's row
// flashes once, and while the tab is in the background its title counts
// new failures ("(2 failed) runq") until the reader comes back. Successes
// arrive silently (the dot just changes colour).

const FLASH_MS = 1600
const BASE_TITLE = 'runq'

/** Flow runs whose failed count just went up (flashing right now). */
export const flashingFlowRuns = ref(new Set<string>())
let unseen = 0

function setTitle() {
  document.title = unseen > 0 ? `(${i18n.global.t('fresh.n_failed', { n: unseen })}) ${BASE_TITLE}` : BASE_TITLE
}

function flash(set: Ref<Set<string>>, key: string) {
  set.value = new Set(set.value).add(key)
  setTimeout(() => {
    const next = new Set(set.value)
    next.delete(key)
    set.value = next
  }, FLASH_MS)
}

/** Watch the flow run list; install once (the layout does). */
export function installFailureWatch(flowRuns: Ref<FlowRunSummary[] | undefined>) {
  let seen: Map<string, number> | null = null
  watch(flowRuns, (list) => {
    if (!list) return
    const now = new Map(list.map((f) => [f.id, f.runs.failed]))
    if (seen) {
      for (const [id, failed] of now) {
        const before = seen.get(id)
        if (before !== undefined && failed > before) {
          flash(flashingFlowRuns, id)
          if (document.hidden) unseen += failed - before
        }
      }
      setTitle()
    }
    seen = now
  }, { immediate: true })
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden && unseen) {
      unseen = 0
      setTitle()
    }
  })
}

/** One page's runs: those that turn failed while it is open flash once. */
export function useRunFlash() {
  const flashing = ref(new Set<string>())
  function watchRuns(runs: Ref<readonly RunView[]>) {
    let before: Map<string, string> | null = null
    watch(runs, (list) => {
      if (!list.length) return
      const now = new Map(list.map((r) => [r.id, r.status]))
      if (before) for (const [id, st] of now) if (st === 'failed' && before.has(id) && before.get(id) !== 'failed') flash(flashing, id)
      before = now
    }, { immediate: true })
  }
  return { flashing, watchRuns }
}
