<template>
  <div v-if="gone" class="nothing">
    <div>{{ t('drafts.expired') }}</div>
    <code>runq draft {{ sourcePath || t('drafts.a_file') }}</code>
  </div>
  <div v-else-if="res && !needsReload" class="draft-page">
    <header class="page-head">
      <div class="lead">
        <h1>{{ d.flow }}</h1>
        <div class="meta">
          <router-link v-if="d.parent_flow_run" :to="{ name: 'flow-run', params: { project: d.project, flowRunId: d.parent_flow_run } }">{{ t('graph.rerun_of', { id: d.parent_flow_run }) }}</router-link>
          <span v-if="d.source_path" class="mono">{{ d.source_path }}</span>
        </div>
      </div>
      <div class="ops">
        <button type="button" class="ghost-btn" :disabled="busy" @click="discard">{{ t('drafts.discard') }}</button>
        <button type="button" class="ghost-btn main" :disabled="busy || !d.new" @click="submit">
          <v-progress-circular v-if="submitting" indeterminate size="14" width="2" />{{ t('drafts.submit_to', { n: d.new, target: d.target }) }}
        </button>
      </div>
    </header>

    <div v-if="previous" class="revision" role="alert">
      {{ t('drafts.conflict', { rev: d.rev }) }}
      <span v-if="d.new !== previous.new">{{ t('drafts.changed_runs', { before: previous.new, after: d.new }) }}</span>
      <span v-if="d.target !== previous.target">{{ t('drafts.changed_target', { from: previous.target, to: d.target }) }}</span>
    </div>

    <!-- What needs a look before submitting; the passed checks as a count -->
    <div v-if="warnings.length || passed.length" class="checks">
      <details v-for="w in warnings" :key="w.key" class="chip warn"><summary>? {{ w.label }}</summary><div class="detail">{{ w.detail }}</div></details>
      <details v-if="passed.length" class="chip"><summary>✓ {{ passed.length }}</summary>
        <div class="detail"><div v-for="c in passed" :key="c.name"><b>{{ c.name }}</b> {{ c.detail }}</div></div>
      </details>
    </div>

    <div class="body">
      <div class="plan">
        <section v-for="b in blocks" :key="b.step" class="panel block" :class="{ lone: isLone(b) }">
          <!-- A step of one run with nothing to tell apart is its own line -->
          <div
            class="block-head" :class="{ on: isLone(b) && picked?.key === b.lines[0].key }" :role="isLone(b) ? 'button' : undefined" :tabindex="isLone(b) ? 0 : undefined"
            @click="isLone(b) && (pickedKey = b.lines[0].key)" @keydown.enter.self="isLone(b) && (pickedKey = b.lines[0].key)"
          >
            <span class="step">{{ b.step }}<span v-if="b.lines.length > 1" class="faint"> ×{{ b.lines.length }}</span></span>
            <span v-if="b.table && named" class="into">→ {{ b.table }}</span>
            <span v-if="b.upstream.length" class="faint">{{ t('drafts.after', { steps: b.upstream.join(', ') }) }}</span>
            <template v-if="isLone(b)">
              <span class="verdict" :class="b.lines[0].verdict">{{ verdictOf(b.lines[0]) }}</span><span class="why">{{ noteOf(b.lines[0]) }}</span>
            </template>
            <v-spacer />
            <!-- How it runs, not what it is: shards split a run, a pack puts
                 several in one scheduler job. -->
            <template v-if="b.fresh">
              <label class="group">{{ t('drafts.shards') }}
                <input type="number" min="1" max="64" :value="d.shards?.[b.step] ?? 1" :disabled="busy" @change="regroup('shards', b.step, $event)">
              </label>
              <label v-if="b.fresh * (d.shards?.[b.step] ?? 1) > 1" class="group">{{ t('drafts.pack') }}
                <input type="number" min="1" max="512" :value="d.pack?.[b.step] ?? 1" :disabled="busy" @change="regroup('pack', b.step, $event)">
              </label>
              <span class="jobs">{{ t('drafts.n_jobs', { n: schedulerJobs(b.fresh, d.shards?.[b.step] ?? 1, d.pack?.[b.step] ?? 1, b.kept) }) }}</span>
            </template>
          </div>
          <AblationTable
            v-if="!isLone(b)" :rows="b.lines" :columns="b.columns" :baseline="b.baseline" :dim="b.lines.map((l) => l.verdict === 'reuse')"
            pickable :current="b.lines.findIndex((l) => l.key === picked?.key)" max-height="min(64vh, 600px)" @pick="(i) => (pickedKey = b.lines[i].key)"
          >
            <template #lead="{ row }"><span class="verdict" :class="row.verdict">{{ verdictOf(row) }}</span></template>
            <template v-if="b.lines.some((l) => l.note)" #head><th /></template>
            <template v-if="b.lines.some((l) => l.note)" #row="{ row }"><td class="why">{{ noteOf(row) }}</td></template>
          </AblationTable>
        </section>
      </div>
      <aside v-if="picked" class="panel side">
        <div class="side-head"><span class="step">{{ picked.run.step }}<span v-if="picked.ordinal" class="faint"> #{{ picked.ordinal }}</span></span></div>
        <div class="label">{{ t('plan.command') }}</div>
        <pre>{{ picked.run.command }}</pre>
        <template v-if="picked.run.reused?.length">
          <div class="label">{{ t('drafts.verdict_reuse') }}</div>
          <code v-for="id in picked.run.reused" :key="id">{{ id }}</code>
        </template>
        <template v-if="submitLine">
          <div class="label">{{ t('drafts.submit_line') }}</div>
          <pre>{{ submitLine }}</pre>
        </template>
      </aside>
    </div>

    <details class="fold"><summary>{{ t('drafts.yaml') }}</summary>
      <code class="edit">runq draft edit {{ d.id }} -f {{ d.source_path || t('drafts.a_file') }}</code>
      <pre>{{ res.source }}</pre>
    </details>
    <details v-if="res.preview" class="fold"><summary>{{ t('drafts.preview_first') }}</summary><pre>{{ res.preview }}</pre></details>
  </div>
  <div v-else-if="query.isError.value" class="nothing">
    <div>{{ t('drafts.load_failed') }}</div>
    <button type="button" class="ghost-btn" @click="query.refetch()">{{ t('common.retry') }}</button>
  </div>
  <v-skeleton-loader v-else type="article, table" />
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { useQueryClient } from '@tanstack/vue-query'
import { draftsApi } from '@/apis/drafts'
import { ApiError } from '@/apis/client'
import { useDraftQuery } from '@/queries/useDraftQueries'
import { qk } from '@/queries/keys'
import { useConfirm } from '@/composables/useConfirm'
import { useConnection } from '@/composables/useConnection'
import { useSnackbar } from '@/composables/useSnackbar'
import AblationTable from '@/components/AblationTable.vue'
import { NOTE_KEYS, keptShards, planBlocks, previewWarnings, schedulerJobs, type PlanBlock, type PlanLine } from '@/utils/draftPlan'
import { tableNames } from '@/utils/flows'
import type { DraftResult, DraftView } from '@/types/api'

/** A draft's page, reached only by its URL: read the plan, set how it is
 *  grouped into scheduler jobs, submit. The flow file is changed from the
 *  command line; the draft lives an hour after the last touch. */
const props = defineProps<{ draftId: string }>()
const { t } = useI18n()
const router = useRouter()
const qc = useQueryClient()
const { confirm } = useConfirm()
const snack = useSnackbar()
const conn = useConnection()

const query = useDraftQuery(() => props.draftId)
const res = computed<DraftResult | null>(() => query.data.value ?? null)
const d = computed(() => res.value!.draft)
const isGone = (e: unknown) => e instanceof ApiError && e.status === 404
const goneNow = ref(false)
const gone = computed(() => goneNow.value || isGone(query.error.value))
const previous = ref<DraftView>()
// An unsuccessful reload must not leave the rejected revision actionable.
const needsReload = computed(() => previous.value && previous.value.rev === res.value?.draft.rev)
watch(() => props.draftId, () => {
  previous.value = undefined
  goneNow.value = false
})
const sourcePath = computed(() => res.value?.draft.source_path ?? '')
// Ask once more when its hour is over: the CLI may have touched it since.
let timer = 0
watch(() => res.value?.draft.expires_at, (at) => {
  window.clearTimeout(timer)
  if (at) timer = window.setTimeout(() => void query.refetch(), Math.max(1000, at * 1000 - Date.now() + 1500))
}, { immediate: true })
onBeforeUnmount(() => window.clearTimeout(timer))

const blocks = computed(() => (res.value ? planBlocks(res.value) : []))
const lines = computed(() => blocks.value.flatMap((b) => b.lines))
const named = computed(() => tableNames(d.value.flow, [...new Set(blocks.value.flatMap((b) => b.table ?? []))]).length > 0)
/** One run, no params: a line, not a table. */
const isLone = (b: PlanBlock) => b.lines.length === 1 && !b.columns.length && !b.table
const pickedKey = ref('')
const picked = computed(() => lines.value.find((l) => l.key === pickedKey.value) ?? lines.value.find((l) => l.verdict !== 'reuse') ?? lines.value[0])

function verdictOf(l: PlanLine): string {
  return l.verdict === 'new_version' ? t('drafts.verdict_new_version', { v: l.version }) : t('drafts.verdict_' + l.verdict)
}
function noteOf(l: PlanLine): string {
  const n = l.note
  const why = n ? (NOTE_KEYS[n] ? t('drafts.note_' + NOTE_KEYS[n]) : n) : ''
  const all = l.run.kept?.length ?? 0
  return all ? [why, t('drafts.shards_again', { n: all - keptShards(l.run), all })].filter(Boolean).join(' · ') : why
}

// ── Checks ──
const short = (s: string) => (s.length > 44 ? s.slice(0, 44) + '…' : s)
const warnings = computed(() => [
  ...(res.value?.preflight ?? []).filter((c) => c.status === 'warning').map((c) => ({ key: c.name, label: c.name, detail: c.detail })),
  ...[...(res.value?.warnings ?? []), ...previewWarnings(res.value?.preview)].map((w) => ({ key: w, label: short(w), detail: w })),
])
const passed = computed(() => (res.value?.preflight ?? []).filter((c) => c.status === 'passed'))
/** The line the scheduler gets, out of the rendered preview (the first run's). */
const submitLine = computed(() => {
  const at = res.value?.preview?.split(/^── submit command .*──$/m)[1]
  const body = at?.split(/^── /m)[0].trim().split('\n') ?? []
  return picked.value?.key === lines.value.find((l) => l.verdict !== 'reuse')?.key ? body[body.length - 1] ?? '' : ''
})

// ── Actions ──
const submitting = ref(false)
const working = ref(false)
const busy = computed(() => submitting.value || working.value)
function offline(): boolean {
  if (conn.connected.value) return false
  snack.error(t('status.offline_action'))
  return true
}
function failed(e: unknown, reviewed?: DraftView) {
  if (reviewed && reviewed.id !== props.draftId) return
  if (isGone(e)) { goneNow.value = true; return }
  if (reviewed && e instanceof ApiError && e.code === 'changed') {
    previous.value = reviewed
    void query.refetch()
    return
  }
  snack.error(e instanceof Error ? e.message : t('common.error'))
}

type Grouping = { shards?: Record<string, number>; pack?: Record<string, number> }
async function putGroups(edit: Grouping) {
  const reviewed = d.value
  working.value = true
  try {
    qc.setQueryData(qk.draft(reviewed.id), await draftsApi.regroup(reviewed.id, reviewed.rev, edit))
    previous.value = undefined
    return true
  } catch (e) { failed(e, reviewed); return false } finally { working.value = false }
}
async function regroup(kind: 'shards' | 'pack', step: string, e: Event) {
  const input = e.target as HTMLInputElement
  const before: Record<string, number> = { ...d.value[kind] }
  const n = Math.max(1, Math.round(Number(input.value) || 1))
  input.value = String(n)
  if (n === (before[step] ?? 1)) return
  if (offline()) { input.value = String(before[step] ?? 1); return }
  if (await putGroups({ [kind]: { ...before, [step]: n } })) {
    snack.undoable(t('drafts.regrouped', { step, what: t('drafts.' + kind), n }), () => void putGroups({ [kind]: before }))
  } else input.value = String(before[step] ?? 1)
}

// The page is the confirmation: submit straight away, unless something
// needs a second look — warnings, or cells that already succeeded.
async function submit() {
  if (busy.value || offline()) return
  const reviewed = d.value
  const label = t('drafts.submit_to', { n: reviewed.new, target: reviewed.target })
  const repeats = lines.value.filter((l) => l.repeats)
  if (warnings.value.length || repeats.length) {
    const names = blocks.value.flatMap((b) => {
      const cells = b.lines.filter((l) => l.repeats).map((l) => `#${l.ordinal}`)
      return cells.length ? [`${b.table ?? b.step} ${cells.join(' ')}`] : []
    })
    const ok = await confirm({
      title: label,
      body: [...warnings.value.map((w) => `? ${w.detail}`), ...(repeats.length ? [t('drafts.rerun_succeeded', { n: repeats.length }), ...names] : [])].join('\n'),
      confirmText: t('drafts.submit_anyway'),
    })
    if (!ok || reviewed.id !== props.draftId || gone.value) return
    // A reconnect can refresh this page while the confirmation is open.
    if (reviewed.rev !== res.value?.draft.rev) {
      previous.value = reviewed
      return
    }
  }
  submitting.value = true
  try {
    const { project, rev, id } = reviewed
    const out = await draftsApi.submit(id, rev)
    void qc.invalidateQueries({ queryKey: qk.flowRuns })
    void qc.invalidateQueries({ queryKey: ['tables'] })
    void qc.invalidateQueries({ queryKey: ['table'] })
    await router.replace({ name: 'flow-run', params: { project, flowRunId: out.flow_run_id } })
  } catch (e) { failed(e, reviewed) } finally { submitting.value = false }
}

// Nothing is lost that the file can't rebuild: no confirm, and the command
// that rebuilds it is in the bar.
async function discard() {
  if (busy.value || offline()) return
  const { id, project } = d.value
  const file = sourcePath.value || t('drafts.a_file')
  try {
    await draftsApi.discard(id)
    snack.success(t('drafts.discarded_rebuild', { file }))
    await router.push({ name: 'project', params: { project } })
  } catch (e) { failed(e) }
}
</script>

<style scoped>
.draft-page { display: flex; flex-direction: column; gap: 16px; }
.mono { font-family: var(--font-mono); font-size: var(--fs-micro); line-height: 21px; }
.faint { color: rgb(var(--v-theme-on-surface-variant)); font-weight: 400; }
.revision { display: flex; flex-wrap: wrap; gap: 4px 12px; padding: 8px 12px; border-left: 3px solid rgb(var(--v-theme-warning)); background: rgb(var(--v-theme-warning), 0.1); }
.checks { display: flex; flex-wrap: wrap; align-items: flex-start; gap: 8px; }
.chip { font-size: var(--fs-meta); border-radius: var(--radius); background: rgb(var(--v-theme-on-surface), 0.05); }
.chip.warn { background: rgb(var(--v-theme-warning), 0.14); }
.chip summary { padding: 3px 10px; cursor: pointer; list-style: none; }
.chip summary::-webkit-details-marker { display: none; }
.chip .detail { padding: 2px 10px 8px; max-width: 72ch; white-space: pre-wrap; overflow-wrap: anywhere; color: rgb(var(--v-theme-on-surface-variant)); }
.chip b { font-weight: 500; color: rgb(var(--v-theme-on-surface)); }
.body { display: grid; grid-template-columns: minmax(0, 1fr) minmax(280px, 380px); gap: 16px; align-items: start; }
.plan { display: flex; flex-direction: column; gap: 12px; min-width: 0; }
.block { padding: 10px 8px 4px; }
.block-head { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 12px; padding: 0 12px 6px; font-size: var(--fs-meta); }
/* a lone line lights up whole, like a row */
.block.lone { padding: 0; }
.lone .block-head { min-height: 44px; padding: 4px 20px; cursor: pointer; border-radius: var(--radius-lg); }
.lone .block-head:hover { background: rgb(var(--v-theme-on-surface), 0.03); }
.lone .block-head.on { background: rgb(var(--v-theme-on-surface), 0.06); }
.block-head:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); }
.step { font-size: var(--fs-base); font-weight: 500; }
.group { display: inline-flex; align-items: center; gap: 6px; color: rgb(var(--v-theme-on-surface-variant)); }
.group input {
  width: 52px; height: 26px; padding: 0 4px 0 8px; border: 1px solid rgb(var(--v-theme-on-surface), 0.18); border-radius: var(--radius-sm);
  background: transparent; color: rgb(var(--v-theme-on-surface)); font-family: var(--font-mono); font-size: var(--fs-micro);
}
.group input:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); }
.jobs { color: rgb(var(--v-theme-on-surface-variant)); font-variant-numeric: tabular-nums; }
.verdict { font-size: var(--fs-micro); white-space: nowrap; }
.verdict.reuse { color: rgb(var(--v-theme-on-surface-variant)); opacity: 0.7; }
.why { font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); text-align: right; }
.side { position: sticky; top: 64px; display: flex; flex-direction: column; gap: 6px; max-height: calc(100vh - 110px); overflow-y: auto; }
.label { margin-top: 6px; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
pre {
  margin: 0; padding: 10px 12px; border-radius: var(--radius); background: rgb(var(--v-theme-on-surface), 0.04);
  font-family: var(--font-mono); font-size: var(--fs-micro); line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere;
}
.fold { font-size: var(--fs-meta); }
.fold summary { cursor: pointer; color: rgb(var(--v-theme-on-surface-variant)); }
.fold summary:hover { color: rgb(var(--v-theme-on-surface)); }
.fold pre { margin-top: 8px; white-space: pre; overflow-x: auto; }
.edit { display: block; margin-top: 8px; background: none; color: rgb(var(--v-theme-on-surface-variant)); }
@media (max-width: 1100px) { .body { grid-template-columns: minmax(0, 1fr); } .side { position: static; max-height: none; } }
</style>
