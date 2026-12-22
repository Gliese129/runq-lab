import { ref } from 'vue'
import type { RunView } from '@/types/api'

// Optimistic state while the next poll loads the durable cancellation intent.
// Module-level singleton so every page renders the same transient state.
const cancelling = ref(new Set<string>())

function markRuns(runIds: string[]) {
  if (runIds.length === 0) return
  cancelling.value = new Set([...cancelling.value, ...runIds])
}

/** Clear entries as soon as a fresh poll shows the run left "running".
 *  Only runs PRESENT in the payload are judged — the set is global, so a
 *  page pruning with its own runs never touches entries it can't see. */
function prune(runs: RunView[]) {
  if (cancelling.value.size === 0 || runs.length === 0) return
  const present = new Map(runs.map(t => [t.id, t.status]))
  const next = new Set([...cancelling.value].filter(id => {
    const status = present.get(id)
    return status === undefined || status === 'running'
  }))
  if (next.size !== cancelling.value.size) cancelling.value = next
}

/** Status to render for a run: overlays the transient cancelling state. */
function displayStatus(t: RunView): string {
  if (t.kill_requested) return 'cancelling'
  return cancelling.value.has(t.id) && t.status === 'running' ? 'cancelling' : t.status
}

export function useCancelling() {
  return { cancelling, markRuns, prune, displayStatus }
}
