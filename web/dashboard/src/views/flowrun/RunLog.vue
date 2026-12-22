<template>
  <!-- A run's log: open at the tail, followed while it is live, jumped
       through by its density curve. One run per instance (keyed by id). -->
  <div class="run-log">
    <!-- Output per minute: its shape says where things happened; a click
         jumps there. -->
    <LogActivityCurve
      v-if="curveOpen && activityPoints.length >= 2" class="mb-2"
      :points="activityPoints" :bucket-minutes="bucketMinutes" :seek-at="seekIndex" @seek="onSeek"
    />
    <LogSurfaceView
      :surface="surface"
      :items="renderItems"
      :log-loading="logLoading"
      :line-number-base="lineNumberBase"
      :start-at-error="run.status === 'failed'"
      :empty-text="run.status === 'pending' ? t(run.waiting ? 'status.task.waiting' : 'task.waiting_start') : t(isActiveRun(run) ? 'log.no_output' : 'log.none')"
    >
      <!-- What the stream is doing -->
      <template #state>
        <span v-if="streamState === 'following' && run.status === 'running'" class="state"><span class="follow-dot" />{{ t('log.following') }}</span>
        <span v-else-if="streamState === 'reconnecting'" class="state warn">{{ t('log.reconnecting') }}</span>
        <span v-if="seekIndex >= 0" class="state">{{ t('activity.jumped_line', { n: seekLine.toLocaleString() }) }}</span>
        <!-- One resume affordance covers both pause reasons (seek, scroll-up). -->
        <button v-if="seekIndex >= 0 || (run.status === 'running' && streamState === 'ready')" type="button" class="link" @click="backToTail">
          {{ t('activity.back_to_tail') }}
        </button>
        <!-- Memory released, the server's file is complete -->
        <span v-if="trimmedLines > 0" class="state">{{ t('log.trimmed', { n: trimmedLines }) }}
          <button type="button" class="link" @click="reloadFromStart">{{ t('log.reload_start') }}</button>
        </span>
      </template>
      <template #tools>
        <span v-if="totalBytes > 0" class="state mono" :title="run.log_path">{{ formatBytes(totalBytes) }}</span>
        <button v-if="canLoadEarlier" type="button" class="link" :disabled="loadingEarlier" @click="loadEarlier">{{ t('log.load_earlier') }}</button>
        <button v-if="!following && endOffset < totalBytes" type="button" class="link" :disabled="loadingMore" @click="loadMore">{{ t('log.load_more') }}</button>
        <button v-if="activityPoints.length >= 2" type="button" class="link" :aria-expanded="curveOpen" @click="curveOpen = !curveOpen">{{ t('activity.title') }}</button>
        <v-menu location="bottom end" :close-on-content-click="false">
          <template #activator="{ props: menu }">
            <button v-bind="menu" type="button" class="link">{{ t('log.processors') }}<v-icon size="14">mdi-chevron-down</v-icon></button>
          </template>
          <v-card class="pa-2" min-width="260">
            <LogSidePanel
              :toggles="logStore.processors"
              :motif-groups="pipelineResult.motifGroups"
              :hidden-group-ids="effectiveHidden"
              :rules="logStore.preDrainRules"
              @toggle-processor="logStore.toggleProcessor"
              @toggle-cluster="toggleGroup"
              @scroll-to-group="scrollToGroup"
              @toggle-rule="logStore.toggleRule"
              @add-rule="logStore.addRule"
              @update-rule="logStore.updateRule"
              @remove-rule="logStore.removeRule"
            />
          </v-card>
        </v-menu>
      </template>
    </LogSurfaceView>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted, onUnmounted, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { runsApi, DEFAULT_LOG_MAX_BYTES } from '@/apis/runs'
import { useSnackbar } from '@/composables/useSnackbar'
import { useActivityQuery } from '@/queries/useFlowRunQueries'
import { isActiveRun } from '@/queries/useRunQueries'
import { useLogSurfaceStore } from '@/stores/logSurface'
import LogActivityCurve from './LogActivityCurve.vue'
import type { ActivityCell } from './activityMath'
import LogSidePanel from '@/components/LogSidePanel.vue'
import LogSurfaceView from '@/components/LogSurfaceView.vue'
import type { ActivityPoint, LogPage, RunView } from '@/types/api'
import { trimLogBuffer } from '@/utils/log/buffer'
import { applyPage as applyCursorPage } from '@/utils/log/cursor'
import { useLogSurface } from '@/composables/useLogSurface'

const props = defineProps<{ run: RunView; flowRunId: string }>()
const snack = useSnackbar()
const logStore = useLogSurfaceStore()
const { t } = useI18n()
const curveOpen = ref(false)
const isActive = computed(() => isActiveRun(props.run))

// ── Log state (byte-offset based, log stream contract v2) ──
const logLines = ref<string[]>([])
/** Lines released from memory by the follow-mode ring buffer. */
const trimmedLines = ref(0)
/** Byte offset of logLines[0] — the backward-paging anchor. */
const firstOffset = ref(0)
const endOffset = ref(0)
const totalBytes = ref(0)
/** The buffer's last line is an unterminated fragment (page.partial). */
const tailPartial = ref(false)
/** Absolute 0-based line number of logLines[0]; -1 = unknown. */
const startLine = ref(-1)

// Absolute line numbers only in the archive view with a known base and an
// untrimmed buffer; the live view hides the column (contract v2).
const lineNumberBase = computed(() =>
  !isActive.value && startLine.value >= 0 && trimmedLines.value === 0 ? startLine.value : -1,
)

// ── Log stream lifecycle ──
// One explicit state instead of independent booleans whose combinations
// were never defined (the GET×SSE offset race, RQ-54, lived exactly in an
// undefined combination):
//
//   loading ──GET settled──▶ ready ◀──toggle/terminal/stream-lost── following
//      ▲                                │
//      └────────── reload ◀─────────────┘
//
// The only legal entry into `following` is FROM `ready` — encoded in the
// `following` setter, so no call site can start SSE before offsets exist.
// `reconnecting` is follow INTENT with the stream down — tail -f
// semantics: the intent never expires, retries back off forever (1s→10s)
// until the stream returns, the user toggles off, or the task ends.
type LogStreamState = 'loading' | 'ready' | 'following' | 'reconnecting'
const streamState = ref<LogStreamState>('loading')

/** v-switch model: a view over streamState with transition legality.
 *  The switch stays ON through `reconnecting` — that IS still following. */
const following = computed({
  get: () => streamState.value === 'following' || streamState.value === 'reconnecting',
  set: (on: boolean) => {
    if (on) {
      if (streamState.value === 'ready') streamState.value = 'following'
      // from `loading`: ignored — illegal transition, not a race to patch
    } else if (streamState.value === 'following' || streamState.value === 'reconnecting') {
      streamState.value = 'ready'
    }
  },
})
const logLoading = ref(false)
const loadingMore = ref(false)
const logContainer = ref<HTMLElement>()

// ── Log activity (cumulative columns, one sample a minute): the curve's
// shape says where things happened; a click jumps there. ──
const activity = useActivityQuery(() => props.run.flow_run_id ?? props.flowRunId, isActive)
const mine = computed(() => activity.data.value?.tasks.find((a) => a.task_id === props.run.id))
const activityPoints = computed<ActivityPoint[]>(() => mine.value?.points ?? [])
const bucketMinutes = computed(() => mine.value?.bucket_minutes || 1)

// ── Click-seek: the curve hands over the sample's CUMULATIVE position —
// activity.tsv counts complete lines, so cumBytes is a line boundary and
// cumLines is the absolute number of the first line after it. ──
const seekIndex = ref(-1)
const seekLine = ref(0)
async function onSeek(cell: ActivityCell & { index: number }) {
  if (seekIndex.value === cell.index) {
    // toggle off, kit behavior
    void backToTail()
    return
  }
  streamState.value = 'loading' // closes SSE; re-entry only via ready
  logLoading.value = true
  try {
    const page = await runsApi.log(props.run.id, {
      offset: cell.cumBytes,
      maxBytes: DEFAULT_LOG_MAX_BYTES,
    })
    trimmedLines.value = 0
    logLines.value = (page.lines ?? []).slice()
    firstOffset.value = page.offset
    endOffset.value = page.next_offset
    totalBytes.value = page.size
    tailPartial.value = !!page.partial
    startLine.value = cell.cumLines
    seekIndex.value = cell.index
    seekLine.value = cell.cumLines + 1
  } catch {
    snack.error(t('common.error'))
  } finally {
    logLoading.value = false
  }
  streamState.value = 'ready'
}

// ── Stick-to-tail (no follow switch): intent is read from behavior.
// Scrolling away while following pauses the stream; scrolling back to
// the bottom re-arms it — but only when the buffer actually ends at the
// file's tail (after a seek it usually doesn't; "back to tail" covers
// that). Hysteresis (60px away / 8px re-stick) absorbs virtualizer
// measurement jitter. Content growth alone fires no scroll event, so
// appends never self-pause.
watch(logContainer, (el, _prev, onCleanup) => {
  if (!el) return
  const onScroll = () => {
    const gap = el.scrollHeight - el.scrollTop - el.clientHeight
    if (streamState.value === 'following' || streamState.value === 'reconnecting') {
      if (gap > 60) following.value = false
    } else if (
      isActive.value &&
      streamState.value === 'ready' &&
      endOffset.value >= totalBytes.value &&
      gap < 8
    ) {
      seekIndex.value = -1
      following.value = true
    }
  }
  el.addEventListener('scroll', onScroll, { passive: true })
  onCleanup(() => el.removeEventListener('scroll', onScroll))
}, { immediate: true })

async function backToTail() {
  seekIndex.value = -1
  logLoading.value = true
  try {
    await reloadTail()
  } catch {
    /* ignore */
  } finally {
    logLoading.value = false
  }
  streamState.value = 'ready'
  if (isActive.value) following.value = true
}

// ── Shared log surface (pipeline, fold state, search) — see useLogSurface.
// The whole object goes to LogSurfaceView; only the pieces the side panel
// and follow mode need are destructured here. ──
const surface = useLogSurface(logLines, logContainer)
const {
  pipelineResult,
  effectiveHidden,
  renderItems,
  toggleGroup,
  scrollToGroup,
  scrollToBottom,
  replaceTailLine,
} = surface

// ── Apply pages through the pure cursor state machine (utils/log/cursor).
// Returns false when the cursor invariant was violated — the caller must
// resync instead of applying the page. ──
function acceptPage(page: LogPage): boolean {
  const action = applyCursorPage(
    { endOffset: endOffset.value, tailPartial: tailPartial.value },
    page,
  )
  switch (action.kind) {
    case 'ignore':
      return true
    case 'reset':
      // Rotation: clear buffer + trim counter; the new array reference
      // makes the incremental pipeline rebuild from scratch.
      trimmedLines.value = 0
      logLines.value = action.lines.slice()
      firstOffset.value = 0
      endOffset.value = action.nextOffset
      totalBytes.value = action.size
      tailPartial.value = action.tailPartial
      startLine.value = -1
      return true
    case 'append': {
      const lines = action.lines
      if (action.mergeFirst && logLines.value.length > 0 && lines.length > 0) {
        // continues chain: glue the first fragment onto our tail line.
        // The watch in useLogSurface can't see a same-length mutation, so
        // the engine is notified explicitly via replaceTailLine.
        const last = logLines.value.length - 1
        const merged = logLines.value[last] + lines[0]
        logLines.value[last] = merged
        replaceTailLine(merged)
        if (lines.length > 1) logLines.value.push(...lines.slice(1))
      } else {
        logLines.value.push(...lines)
      }
      endOffset.value = action.nextOffset
      totalBytes.value = action.size
      tailPartial.value = action.tailPartial
      return true
    }
    case 'resync':
      return false
  }
}

/** Seed/replace the whole buffer from one tail-opened page. */
function seedFromTail(page: LogPage, active: boolean) {
  trimmedLines.value = 0
  logLines.value = (page.lines ?? []).slice()
  firstOffset.value = page.offset
  endOffset.value = page.next_offset
  totalBytes.value = page.size
  tailPartial.value = !!page.partial
  startLine.value =
    !active && page.start_line != null && page.start_line >= 0 ? page.start_line : -1
}

// ── Open / reload: live AND archive both open from the tail; only the
// archive first page asks for line counts (count_lines=1). ──
async function reloadTail() {
  const active = isActive.value
  const page = await runsApi.log(props.run.id, {
    tail: true,
    maxBytes: DEFAULT_LOG_MAX_BYTES,
    countLines: !active,
  })
  seedFromTail(page, active)
  nextTick(() => scrollToBottom())
}

/** Re-read the log from byte 0 (recovers ring-buffer-trimmed history). */
async function reloadFromStart() {
  streamState.value = 'loading' // closes SSE; re-entry only via ready
  trimmedLines.value = 0
  logLoading.value = true
  try {
    const page = await runsApi.log(props.run.id, { offset: 0, maxBytes: DEFAULT_LOG_MAX_BYTES })
    logLines.value = (page.lines ?? []).slice()
    firstOffset.value = 0
    endOffset.value = page.next_offset
    totalBytes.value = page.size
    tailPartial.value = !!page.partial
    startLine.value = 0 // buffer head IS the file head
  } catch {
    /* ignore */
  } finally {
    logLoading.value = false
  }
  streamState.value = 'ready'
}

// ── Forward paging (archive, buffer not yet at EOF) ──
async function loadMore() {
  if (endOffset.value >= totalBytes.value) return
  loadingMore.value = true
  try {
    const page = await runsApi.log(props.run.id, {
      offset: endOffset.value,
      maxBytes: DEFAULT_LOG_MAX_BYTES,
    })
    if (!acceptPage(page)) void resync()
  } catch {
    /* ignore */
  } finally {
    loadingMore.value = false
  }
}

// ── Backward paging (archive "Load earlier") ──
// Requests [max(0, firstOffset − budget), firstOffset). firstOffset is a
// line boundary after tail-open, so the page's next_offset lands exactly
// on it; when the window START falls mid-line the first entry is a
// continuation fragment shown as its (head-truncated) line — the 1 entry
// = 1 line accounting still holds, so start_line just decrements by the
// prepended count. No auto-trim on backward paging (contract v2).
const loadingEarlier = ref(false)
const canLoadEarlier = computed(
  () => !isActive.value && !following.value && firstOffset.value > 0 && trimmedLines.value === 0,
)

async function loadEarlier() {
  if (loadingEarlier.value || firstOffset.value <= 0) return
  loadingEarlier.value = true
  try {
    const target = firstOffset.value
    const start = Math.max(0, target - DEFAULT_LOG_MAX_BYTES)
    const page = await runsApi.log(props.run.id, { offset: start, maxBytes: target - start })
    if (firstOffset.value !== target) return // raced with rotation/reload: drop
    const lines = page.lines ?? []
    if (lines.length === 0) return
    // Prepend: the new array reference makes the pipeline reset (accepted).
    logLines.value = [...lines, ...logLines.value]
    firstOffset.value = page.offset
    if (startLine.value >= 0) {
      // page.partial here means a mega-line fragment that never reached a
      // newline — it belongs to the SAME line as our previous head, so the
      // per-entry accounting breaks: fall back to "base unknown".
      const base = startLine.value - lines.length
      startLine.value = page.partial || base < 0 ? -1 : base
    }
  } catch {
    /* ignore */
  } finally {
    loadingEarlier.value = false
  }
}

// ── SSE follow mode ──
let eventSource: EventSource | null = null

function startFollow() {
  stopFollow()
  eventSource = runsApi.logStream(props.run.id, endOffset.value, DEFAULT_LOG_MAX_BYTES)
  eventSource.addEventListener('lines', (e: MessageEvent) => {
    try {
      const page: LogPage = JSON.parse(e.data)
      // Cursor state machine: rotated → reset, continues → fragment merge,
      // duplicates → dropped. A violated offset assertion does NOT drop
      // the page silently anymore — it converts into a resync, which also
      // re-opens the stream from the repaired cursor (the current stream's
      // server-side cursor is out of sync with ours by definition here).
      if (!acceptPage(page)) {
        void resync(true)
        return
      }
      // Follow mode = pinned to tail: safe to release the oldest lines
      // (server file keeps everything; a banner explains the gap).
      trimmedLines.value += trimLogBuffer(logLines.value)
      nextTick(() => scrollToBottom())
    } catch {
      /* ignore parse errors */
    }
  })
  eventSource.onopen = () => {
    // Stream (re)established: reconnecting → following, backoff resets.
    reconnectDelay = 1_000
    if (streamState.value === 'reconnecting') streamState.value = 'following'
  }
  eventSource.onerror = () => {
    // ONE recovery path owns every failure mode. Native auto-reconnect is
    // deliberately killed here (close()): it lingers in CONNECTING with
    // the ORIGINAL URL and — as observed on a real daemon restart — can
    // spin there forever without recovering (RQ-54). We reconnect
    // ourselves from the LATEST endOffset instead; onopen flips back to
    // `following`. tail -f semantics: the intent never expires.
    stopFollow()
    if (streamState.value === 'following') {
      streamState.value = 'reconnecting' // state watcher schedules the loop
    } else if (streamState.value === 'reconnecting') {
      scheduleReconnect() // a retry attempt failed — schedule the next one
    }
  }
}

// ── Infinite reconnect loop (event-driven): each attempt aligns the
// buffer with one GET, then reopens the stream; a failed attempt fires
// onerror again, which schedules the next one with doubled backoff. ──
let reconnectTimer: ReturnType<typeof setTimeout> | null = null
let reconnectDelay = 1_000
function scheduleReconnect() {
  if (reconnectTimer) return
  reconnectTimer = setTimeout(async () => {
    reconnectTimer = null
    if (streamState.value !== 'reconnecting') return
    reconnectDelay = Math.min(reconnectDelay * 2, 10_000)
    try {
      const from = endOffset.value
      const page = await runsApi.log(props.run.id, {
        offset: from,
        maxBytes: DEFAULT_LOG_MAX_BYTES,
      })
      if (endOffset.value === from) acceptPage(page)
    } catch {
      /* backend still down — the reopened stream will error again */
    }
    if (streamState.value === 'reconnecting') startFollow() // onopen flips back
  }, reconnectDelay)
}

// ── Resync: the single recovery path (contract v2). One GET from our
// endOffset pulls the buffer level; if that GET fails (or its page still
// violates the cursor), reload the whole tail; only THAT failing surfaces
// the degraded snackbar. ──
let resyncing = false
async function resync(restartStream = false) {
  if (resyncing) return
  resyncing = true
  try {
    const from = endOffset.value
    let ok = false
    try {
      const page = await runsApi.log(props.run.id, {
        offset: from,
        maxBytes: DEFAULT_LOG_MAX_BYTES,
      })
      // If something already advanced the cursor meanwhile, that path
      // owns the buffer now — this resync is settled.
      ok = endOffset.value !== from || acceptPage(page)
    } catch {
      ok = false
    }
    if (!ok) {
      try {
        await reloadTail()
      } catch {
        // Backend unreachable. If we were following, the intent survives:
        // hand recovery to the infinite reconnect loop instead of giving
        // up (tail -f semantics). Outside follow, surface it once.
        if (streamState.value === 'following') streamState.value = 'reconnecting'
        else if (streamState.value !== 'reconnecting') snack.warn(t('log.stream_lost'))
        return
      }
    }
    if (restartStream && streamState.value === 'following') startFollow()
  } finally {
    resyncing = false
  }
}

function stopFollow() {
  if (eventSource) {
    eventSource.close()
    eventSource = null
  }
}

// Side effects live on the STATE transition, not on scattered call sites.
watch(streamState, (state, prev) => {
  if (state === 'following') {
    // Coming back from `reconnecting`, the retry loop already opened the
    // stream (onopen brought us here) — restarting would kill it.
    if (prev !== 'reconnecting') {
      startFollow()
      nextTick(() => scrollToBottom())
    }
  } else if (state === 'reconnecting') {
    scheduleReconnect()
  } else {
    stopFollow()
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = null
    }
    reconnectDelay = 1_000
  }
})

// Polling is the parent's; this only drives following across the
// active/terminal transition.
watch(isActive, async (active, prev) => {
  if (active) {
    // Legal only from `ready` — the setter enforces it, so a task query
    // that resolves before the initial GET simply no-ops here and
    // opening seeds follow after loading.
    if (!prev) following.value = true
  } else {
    following.value = false // closes SSE via the following watcher
    if (prev) {
      if (!opened.value) return
      // The stream may die before the final buffered lines flush — fetch
      // once from our cursor so the exit message is never missing.
      try {
        const tailFrom = endOffset.value
        const page = await runsApi.log(props.run.id, {
          offset: tailFrom,
          maxBytes: DEFAULT_LOG_MAX_BYTES,
        })
        // Generation guard: if SSE advanced the offset while this request
        // was in flight, the same lines already rendered — drop the page.
        if (endOffset.value !== tailFrom) return
        if (!acceptPage(page)) void resync()
      } catch {
        /* best effort */
      }
    }
  }
})

function formatBytes(b: number): string {
  if (b < 1024) return `${b} B`
  if (b < 1024 * 1024) return `${(b / 1024).toFixed(1)} KB`
  if (b < 1024 * 1024 * 1024) return `${(b / (1024 * 1024)).toFixed(1)} MB`
  return `${(b / (1024 * 1024 * 1024)).toFixed(1)} GB`
}

// ── Open: one tail read (an SFTP round trip on remote targets), then
// follow while the run is live. The parent mounts this per run. ──
const opened = ref(false)
onMounted(async () => {
  opened.value = true
  logLoading.value = true
  try {
    await reloadTail()
  } catch {
    /* an empty surface says it */
  } finally {
    logLoading.value = false
  }
  streamState.value = 'ready' // GET settled: offsets are now trustworthy
  if (isActive.value) following.value = true
  nextTick(() => scrollToBottom())
})

onUnmounted(() => {
  streamState.value = 'loading'
  stopFollow()
  if (reconnectTimer) clearTimeout(reconnectTimer)
})
</script>

<style scoped>
.state { font-size: var(--fs-meta); display: inline-flex; align-items: center; gap: 6px; color: rgb(var(--v-theme-on-surface-variant)); }
.state.warn { color: rgb(var(--v-theme-warning)); }
.mono { font-family: var(--font-mono); font-size: var(--fs-micro); }
.link { display: inline-flex; align-items: center; border: none; background: none; padding: 0; cursor: pointer; color: rgb(var(--v-theme-on-surface-variant)); font-family: inherit; font-size: var(--fs-meta); margin-left: 6px; }
.link:hover { color: rgb(var(--v-theme-on-surface)); }
/* Live-tail indicator: a breathing dot, the "recording" idiom. */
.follow-dot {
  width: 6px; height: 6px; border-radius: 50%; display: inline-block;
  background: rgb(var(--v-theme-primary)); animation: status-pulse var(--pulse-dur) ease-in-out infinite;
}
</style>
