<template>
  <div v-if="d && fr" class="flow-run">
    <header class="page-head">
      <div class="lead">
        <div class="title-row">
          <h1>{{ fr.flow }}</h1>
          <!-- The flow's other runs, one click away -->
          <v-menu v-if="siblings.length > 1" location="bottom start" max-height="360">
            <template #activator="{ props: menu }">
              <button v-bind="menu" type="button" class="seq">#{{ fr.seq }}<v-icon size="14">mdi-chevron-down</v-icon></button>
            </template>
            <v-list density="compact">
              <v-list-item v-for="s in siblings" :key="s.id" :active="s.id === fr.id" :to="{ name: 'flow-run', params: { project, flowRunId: s.id } }">
                <template #prepend><StatusDot :status="s.status" kind="job" :size="8" class="mr-3" /></template>
                <v-list-item-title class="text-body-2">#{{ s.seq }} · {{ shortDate(s.created_at) }}</v-list-item-title>
              </v-list-item>
            </v-list>
          </v-menu>
          <span v-else class="seq plain">#{{ fr.seq }}</span>
          <button type="button" class="id" :title="t('common.copy')" @click="copyId">{{ fr.id }}</button>
          <span v-if="fr.archived" class="archived">{{ t('job.archived_tag') }}</span>
        </div>
        <div class="meta">
          <span :title="new Date(fr.created_at * 1000).toLocaleString()">{{ relativeTime(fr.created_at) }}</span>
          <span>· {{ fr.target }}</span>
          <span v-if="fr.reused">· {{ t('graph.n_reused', { n: fr.reused }) }}</span>
          <span v-if="fr.parent_flow_run">· <router-link :to="{ name: 'flow-run', params: { project, flowRunId: fr.parent_flow_run } }">{{ t('graph.rerun_of', { id: parentLabel }) }}</router-link></span>
          <span v-if="fr.note">· {{ fr.note }}</span>
          <span v-if="isStale(fr)" class="stale">◷ {{ staleText(t, fr.refreshed_at, relativeTime) }}</span>
        </div>
        <StatusPhraseText class="counts" :phrase="flowRunPhrase({ ...fr, steps: d.steps }, t)" />
      </div>
      <div class="ops">
        <button v-if="fr.runs.failed > 0" type="button" class="ghost-btn" :disabled="drafting" @click="rerun({})">{{ t('graph.rerun_failed') }}</button>
        <button v-if="live" type="button" class="ghost-btn danger" :disabled="killing" @click="killAll">{{ t('graph.kill_all') }}</button>
        <v-menu location="bottom end">
          <template #activator="{ props: menu }">
            <button v-bind="menu" type="button" class="ghost-btn icon" :aria-label="t('job.more_actions')"><v-icon size="16">mdi-dots-horizontal</v-icon></button>
          </template>
          <v-list density="compact">
            <!-- What succeeded runs again only from here, spelled out. -->
            <v-list-item :disabled="drafting" @click="rerun({ all: true })"><v-list-item-title class="text-body-2">{{ t('graph.rerun_all') }}</v-list-item-title></v-list-item>
            <v-list-item v-if="isPoll" @click="refresh"><v-list-item-title class="text-body-2">{{ t('job.refresh') }}</v-list-item-title></v-list-item>
            <v-list-item v-if="wandb" :href="wandb.url" target="_blank"><v-list-item-title class="text-body-2">W&B ↗</v-list-item-title></v-list-item>
            <v-list-item v-if="!live" @click="toggleArchive"><v-list-item-title class="text-body-2">{{ t(fr.archived ? 'archive.unarchive' : 'archive.archive') }}</v-list-item-title></v-list-item>
          </v-list>
        </v-menu>
      </div>
    </header>

    <!-- Nothing waits for anything: no graph to draw. The steps stand side
         by side, each as its cells. -->
    <div v-if="flat" class="steps">
      <section v-for="s in d.steps" :key="s.name" class="panel step-card" :class="{ wide: !gridOf(s.name) }">
        <div class="step-head">
          <span class="step-name">{{ s.name }}</span>
          <span class="what">{{ stepWhat(s, t).what }}</span>
          <router-link
            v-if="s.experiment_id" class="table-link" :title="s.table"
            :to="{ name: 'table', params: { project, tableId: s.experiment_id }, query: { run: fr.id } }"
          ><span class="swatch" :style="{ background: color(project) }" />{{ s.table || t('graph.cells', { n: s.cells?.length ?? 0 }) }} ↗</router-link>
        </div>
        <StatusPhraseText v-if="countParts(s.counts).length > 1" class="step-counts" :phrase="statusPhrase(s.counts, t, s.waiting)" />
        <StepRuns :runs="runsOf(s.name)" :selected="run?.id ?? ''" :failing="failing" :now="now" @select="selectRun" />
      </section>
    </div>
    <section v-else class="panel">
      <div class="panel-title">{{ t('graph.title') }}</div>
      <RunGraph
        :nodes="nodes" :selected="stepName" :still="isStale(fr)" :project="project" :flow-run-id="fr.id" :flow="fr.flow" :color="color(project)"
        @select="selectStep"
      />
    </section>

    <section v-if="step && run" class="panel step-panel">
      <template v-if="!flat && stepRuns.length > 1">
        <div class="step-head">
          <span class="step-name">{{ step.name }}</span>
          <span class="what">{{ stepWhat(step, t).what }}</span>
          <StatusPhraseText class="step-counts" :phrase="statusPhrase(step.counts, t, step.waiting)" />
        </div>
        <StepRuns :runs="stepRuns" :selected="run.id" :failing="failing" :now="now" @select="selectRun" />
      </template>
      <RunPanel
        :run="run" :title="title" :tab="tab" :project="project" :flow-run-id="fr.id"
        :known="known" :varying="varying" :busy="drafting" @update:tab="setTab" @rerun="(r) => rerun({ runs: [r.id] })"
      />
    </section>
    <KillDialog v-model="choosing" :flow="fr.flow" :seq="fr.seq" :project="project" :runs="going" @kill="kill" />
  </div>

  <div v-else-if="notFound" class="nothing">
    <ChibiMascot :size="64" mood="sad" class="mb-2" />
    <div>{{ t('graph.not_found', { id: flowRunId }) }}</div>
    <router-link :to="{ name: 'project', params: { project } }">{{ project }}</router-link>
  </div>
  <div v-else-if="query.isError.value" class="nothing">
    <div>{{ t('graph.load_failed') }}</div>
    <button type="button" class="ghost-btn" @click="query.refetch()">{{ t('common.retry') }}</button>
  </div>
  <v-skeleton-loader v-else type="article, image" />
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { flowRunsApi } from '@/apis/flowRuns'
import { ApiError } from '@/apis/client'
import { isLive, useFlowRunActions, useFlowRunQuery, useProjectFlowRunsQuery } from '@/queries/useFlowRunQueries'
import { useRunQuery } from '@/queries/useRunQueries'
import { useConfigStore } from '@/stores/config'
import { useCancelling } from '@/composables/useCancelling'
import { useConfirm } from '@/composables/useConfirm'
import { useConnection } from '@/composables/useConnection'
import { useRunFlash } from '@/composables/useFailureWatch'
import { useProjectColors } from '@/composables/useProjectColors'
import { useSeenFailures } from '@/composables/useSeenFailures'
import { useSnackbar } from '@/composables/useSnackbar'
import ChibiMascot from '@/components/ChibiMascot.vue'
import RunGraph from '@/components/RunGraph.vue'
import StatusDot from '@/components/StatusDot.vue'
import StatusPhraseText from '@/components/StatusPhraseText.vue'
import { ablationColumns } from '@/utils/ablation'
import { cellGrid, gridLabel } from '@/utils/cellGrid'
import { isStale, staleText } from '@/utils/freshness'
import { countParts, lookFirst, openingStep, stepNodes, stepWhat, type StepNode } from '@/utils/flowGraph'
import { relativeTime, shortDate } from '@/utils/relativeTime'
import { flowRunPhrase, statusPhrase } from '@/utils/statusPhrase'
import { wandbProjectUrl } from '@/utils/wandbUrl'
import type { RunView } from '@/types/api'
import KillDialog from './KillDialog.vue'
import RunPanel from './RunPanel.vue'
import StepRuns from './StepRuns.vue'
import { tabOf, type RunTab } from './runTabs'

/** A flow run's page (/projects/p/fr-…[/tk-…]): its graph, and the picked
 *  step's runs under it. Runs are stopped as a whole graph; a rerun is a
 *  draft to review, never a run started from here. */
const props = defineProps<{ project: string; flowRunId: string; runId?: string }>()
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const snack = useSnackbar()
const config = useConfigStore()
const conn = useConnection()
const { confirm } = useConfirm()
const color = useProjectColors()

const query = useFlowRunQuery(() => props.flowRunId)
const d = computed(() => query.data.value ?? null)
const fr = computed(() => d.value?.flow_run ?? null)
const notFound = computed(() => query.error.value instanceof ApiError && query.error.value.status === 404)
const live = computed(() => !!fr.value && isLive(fr.value))
const isPoll = computed(() => (d.value?.capabilities ?? config.capabilitiesFor(fr.value?.target)).state_model === 'poll')
const wandb = computed(() => wandbProjectUrl((d.value?.runs ?? []).map((r) => r.links?.wandb), d.value?.wandb?.base_url))

const { displayStatus, prune } = useCancelling()
watch(() => d.value?.runs, (runs) => { if (runs) prune(runs) })

// Opening a flow run is looking at it: the overview stops asking.
const { markSeen } = useSeenFailures()
watch(fr, (f) => { if (f) markSeen(f.id, f.finished_at) }, { immediate: true })

// The flow's runs, newest first, for the number in the title.
const listQuery = useProjectFlowRunsQuery(() => props.project)
const siblings = computed(() => {
  const f = fr.value
  if (!f) return []
  const all = (listQuery.data.value ?? []).filter((x) => x.flow === f.flow && x.section === f.section)
  return (all.some((x) => x.id === f.id) ? all : [...all, f]).sort((a, b) => b.seq - a.seq)
})
const parentLabel = computed(() => {
  const p = siblings.value.find((x) => x.id === fr.value?.parent_flow_run)
  return p ? `#${p.seq}` : fr.value?.parent_flow_run ?? ''
})

const now = ref(Date.now() / 1000)
const tick = window.setInterval(() => { now.value = Date.now() / 1000 }, 10_000)
onBeforeUnmount(() => window.clearInterval(tick))
const flat = computed(() => nodes.value.every((n) => n.kind === 'run' && !n.external && !n.upstream.length))
const nodes = computed(() => stepNodes(d.value?.steps ?? [], d.value, t, now.value))

// ── Selection: the run in the URL picks its step; without one, the step
// that needs a look. ──
const runs = computed(() => d.value?.runs ?? [])
const known = computed(() => [...runs.value, ...(d.value?.upstreams ?? [])])
const stepName = computed(() => runs.value.find((r) => r.id === props.runId)?.step ?? openingStep(d.value?.steps ?? []))
const step = computed(() => d.value?.steps.find((s) => s.name === stepName.value) ?? null)
const runsOf = (name: string) => runs.value.filter((r) => r.step === name)
const stepRuns = computed(() => runsOf(stepName.value))
const picked = computed(() => stepRuns.value.find((r) => r.id === props.runId) ?? lookFirst(stepRuns.value)[0] ?? null)
// The detail adds what lists leave out (command, where each param went).
const runQuery = useRunQuery(() => picked.value?.id ?? '', () => props.flowRunId)
const run = computed<RunView | null>(() => {
  const p = picked.value, full = runQuery.data.value
  return p && full?.id === p.id ? { ...p, ...full, role: p.role, waiting: p.waiting && full.status === 'pending' } : p
})

function selectRun(id: string) {
  void router.replace({ name: 'flow-run', params: { project: props.project, flowRunId: props.flowRunId, runId: id }, query: route.query })
}
function selectStep(n: StepNode) {
  if (n.external) {
    const u = n.external
    void router.push({ name: 'flow-run', params: { project: props.project, flowRunId: u.flow_run_id ?? props.flowRunId, runId: u.id } })
    return
  }
  const first = lookFirst(runs.value.filter((r) => r.step === n.name))[0]
  if (first) selectRun(first.id)
}
const tab = computed(() => tabOf(route.query.tab))
function setTab(v: RunTab) { void router.replace({ query: { ...route.query, tab: v === 'log' ? undefined : v } }) }

// A run among its siblings is told apart by the params they differ in.
const columns = computed(() => ablationColumns(stepRuns.value.map((r) => ({ params: r.params ?? {} }))).columns)
const varying = computed(() => new Set(stepRuns.value.length > 1 ? columns.value.map((c) => c.name) : []))

// Which run the panel shows, in the words of the table it was picked from.
const grids = computed(() => new Map((d.value?.steps ?? []).map((s) => [s.name, cellGrid(runsOf(s.name))])))
const gridOf = (name: string) => {
  const rs = runsOf(name), cut = rs.length > 1 && (rs[0].shard_count ?? 1) === rs.length // one cell, only shards: a strip
  return cut ? null : grids.value.get(name) ?? null
}
const title = computed(() => {
  const r = run.value
  if (!r || stepRuns.value.length === 1) return step.value?.name
  const shard = (r.shard_count ?? 1) > 1 ? `${(r.shard_index ?? 0) + 1}/${r.shard_count}` : ''
  return [flat.value ? step.value?.name : '', gridLabel(grids.value.get(stepName.value) ?? null, r.id) || (r.cell ? `#${r.cell}` : ''), shard].filter(Boolean).join(' · ')
})

// A run that just failed flashes once.
const { flashing: failing, watchRuns } = useRunFlash()
watchRuns(runs)

// ── Actions ──
const actions = useFlowRunActions()
const killing = computed(() => actions.kill.isPending.value)
const drafting = ref(false)
function offline(): boolean {
  if (conn.connected.value) return false
  snack.error(t('status.offline_action'))
  return true
}
async function rerun(what: { runs?: string[]; all?: boolean }) {
  if (offline() || drafting.value) return
  drafting.value = true
  try {
    const res = await flowRunsApi.rerun(props.flowRunId, what)
    await router.push({ name: 'draft', params: { draftId: res.draft.id } })
  } catch (e: any) { snack.error(e?.message || t('common.error')) } finally { drafting.value = false }
}
// Runs another flow run needs too are the researcher's call; without any,
// the plain confirm does.
const going = computed(() => runs.value.filter((r) => !['success', 'failed', 'killed'].includes(r.status)))
const choosing = ref(false)
async function killAll() {
  if (offline() || !fr.value) return
  if (going.value.some((r) => r.shared_with?.length)) { choosing.value = true; return }
  const queued = going.value.filter((r) => r.status === 'pending' || r.status === 'paused').length
  const ok = await confirm({
    title: t('confirm.kill_graph_title', { flow: fr.value.flow, seq: fr.value.seq }),
    body: t('confirm.kill_graph_body', { running: going.value.length - queued, queued }),
    confirmText: t('confirm.kill_graph_do', { n: going.value.length }),
    cancelText: t('confirm.kill_graph_keep'),
    danger: true,
  })
  if (ok) await kill(false)
}
async function kill(shared: boolean) {
  choosing.value = false
  try { await actions.kill.mutateAsync({ id: props.flowRunId, shared }) } catch (e: any) { snack.error(e?.message || t('common.error')) }
}
async function refresh() {
  if (offline()) return
  try {
    const r = await actions.refresh.mutateAsync(props.flowRunId)
    if (!r.refreshed) snack.info(t('targets.refresh_skipped', { reason: r.reason ?? '' }))
  } catch (e: any) { snack.error(e?.message || t('common.error')) }
}
async function toggleArchive() {
  if (offline() || !fr.value) return
  const { id, archived } = fr.value
  const set = (on: boolean) => (on ? actions.archive : actions.unarchive).mutateAsync(id)
  try {
    await set(!archived)
    snack.undoable(t(archived ? 'archive.run_back' : 'archive.run_done'), () => { set(archived).catch((e: any) => snack.error(e?.message || t('common.error'))) })
  } catch (e: any) { snack.error(e?.message || t('common.error')) }
}
async function copyId() {
  try { await navigator.clipboard.writeText(props.flowRunId); snack.success(t('common.copied')) } catch { snack.error(t('common.error')) }
}
</script>

<style scoped>
.flow-run { display: flex; flex-direction: column; gap: 20px; }
.seq {
  display: inline-flex; align-items: center; gap: 2px; border: none; background: none; padding: 0; cursor: pointer;
  font-size: var(--fs-heading); color: rgb(var(--v-theme-on-surface-variant)); font-variant-numeric: tabular-nums;
}
.seq:not(.plain):hover { color: rgb(var(--v-theme-on-surface)); }
.seq.plain { cursor: default; }
.id { border: none; background: none; padding: 0; cursor: pointer; font-family: var(--font-mono); font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.id:hover { color: rgb(var(--v-theme-on-surface)); }
.archived { font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.counts { display: block; margin-top: 8px; font-size: var(--fs-meta); }
.ghost-btn.icon { padding: 0 8px; }
.step-panel { display: flex; flex-direction: column; gap: 12px; }
.step-head { display: flex; align-items: baseline; flex-wrap: wrap; gap: 4px 12px; }
.steps { display: flex; flex-wrap: wrap; gap: 12px; }
.step-card { display: flex; flex-direction: column; gap: 10px; min-width: 0; max-width: 100%; }
.step-card.wide { flex: 1 1 100%; }
.table-link { display: inline-flex; align-items: center; gap: 6px; font-size: var(--fs-meta); text-decoration: none; color: rgb(var(--v-theme-on-surface-variant)); }
.table-link:hover { color: rgb(var(--v-theme-on-surface)); }
.swatch { flex: none; width: 8px; height: 8px; border-radius: 2px; }
.step-name { font-size: var(--fs-heading); font-weight: 500; }
.what { font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.step-counts { font-size: var(--fs-meta); }
</style>
