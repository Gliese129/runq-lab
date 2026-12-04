<template>
  <div v-if="detail">
    <JobHeader
      :detail="detail"
      :swept-params="comparedParams"
      :cells="cells"
      :status-of="displayStatus"
      :is-poll="caps.state_model === 'poll'"
      :refreshing="refreshing"
      :killing="killing"
      :archiving="archiving"
      @kill="killJob"
      @open-cell="openCellNamed"
      @refresh="onRefresh"
      @archive="archiveJob"
      @unarchive="unarchiveJob"
    />

    <!-- An append waiting to be submitted is news: one line up top, so it
         is not lost under a long table; it opens the submissions below. -->
    <div v-for="(d, k) in intoDrafts" :key="d.id" class="pending-line">
      <v-icon size="14">mdi-pencil-outline</v-icon>
      <button type="button" class="pending-open" @click="showPendingDraft(d.id)">
        {{ t('drafts.pending_line', { seq: batches.length + 1 + k, what: t('drafts.runs', d.rows) }) }}<span v-if="d.note" class="pending-note"> · {{ d.note }}</span>
      </button>
      <router-link class="pending-review" :to="{ name: 'draft', params: { draftId: d.id } }">{{ t('ov.review') }}</router-link>
    </div>

    <!-- Tabs: cells | results | curves | files. Deep-linkable via ?tab=;
         older links (?tab=tasks / plan) land on cells. -->
    <v-tabs v-model="tab" density="compact" class="mb-3" color="primary">
      <v-tab value="cells" size="small">{{ t('job.tab_plan') }} ({{ cells.length }})</v-tab>
      <v-tab value="results" size="small">{{ t('job.tab_results') }}</v-tab>
      <v-tab value="curves" size="small">{{ t('job.tab_curves') }}</v-tab>
      <v-tab value="data" size="small">{{ t('job.tab_data') }}</v-tab>
    </v-tabs>

    <!-- Cells: each cell (row name) once, with the version it shows — the
         pinned one, else the latest (pinning happens in its details). A row
         unfolds its details right under it (?cell=), one cell at a time. -->
    <div v-if="tab === 'cells'" class="cells-layout">
      <div class="cells-main">
        <!-- Logged metrics beside the cells (picked here, remembered per
             experiment); results tables live in the Results tab. -->
        <div v-if="detail.metric_keys?.length" class="metric-pick">
          <v-menu v-model="metricMenu" :close-on-content-click="false" location="bottom end" max-height="420">
            <template #activator="{ props: menu }">
              <button v-bind="menu" type="button" class="metric-btn">
                <v-icon size="14">{{ shownMetrics.length ? 'mdi-chart-bar' : 'mdi-plus' }}</v-icon>
                <span>{{ shownMetrics.length ? t('cells.metrics_n', { n: shownMetrics.length }) : t('cells.show_metric') }}</span>
              </button>
            </template>
            <v-card min-width="320" max-width="460">
              <v-text-field
                v-model="metricFilter" :placeholder="t('cells.find_metric')" density="compact" variant="plain"
                prepend-inner-icon="mdi-magnify" hide-details autofocus class="px-3"
              />
              <v-list density="compact">
                <v-list-item v-if="shownMetrics.length" @click.stop="clearMetrics">
                  <v-list-item-title class="text-body-2">{{ t('cells.hide_metric') }}</v-list-item-title>
                </v-list-item>
                <v-list-item v-for="k in metricChoices" :key="k" :active="shownMetrics.includes(k)" @click.stop="toggleMetric(k)">
                  <template #prepend><v-icon size="14" class="mr-2">{{ shownMetrics.includes(k) ? 'mdi-check' : '' }}</v-icon></template>
                  <v-list-item-title class="text-body-2 mono">{{ k }}</v-list-item-title>
                </v-list-item>
              </v-list>
            </v-card>
          </v-menu>
        </div>
        <div v-if="pickedCount" class="pick-bar">
          <span>{{ t('cells.selected_n', { n: pickedCount }) }}</span>
          <v-btn v-if="pickedLive.length" size="small" variant="text" class="kill" @click="killPicked">
            {{ t('cells.kill_n', { n: pickedLive.length }) }}
          </v-btn>
          <v-btn size="small" variant="text" @click="picked = cells.map(() => false)">{{ t('cells.clear') }}</v-btn>
        </div>
        <CellsTable
          v-if="detail.plan"
          :plan="detail.plan"
          :cells="cells"
          :status-of="displayStatus"
          :metrics="shownMetrics"
          :selected="picked"
          :current="currentIndex"
          :tags="cellTags"
          :accent="cellAccent"
          :dim="cellDim"
          :flash="cells.map((c) => cellFlash.flashing.value.has(c.name))"
          :version-title="whyOf"
          :hint="t('cells.hint')"
          @open="openCell"
          @toggle="(i) => (picked[i] = !picked[i])"
          @toggle-all="(on) => (picked = cells.map(() => on))"
        >
          <template #expand>
            <CellPanel
              v-if="currentCell"
              :cell="currentCell"
              :batches="batches"
              :status-of="displayStatus"
              @pin="(id: string) => pin(currentCell!.name, id)"
              @close="closeCell"
              @open="onClickTask"
              @kill="onKillTask"
            />
          </template>
        </CellsTable>

        <!-- Looked at when something seems off, so folded: the full plan
             table (every param, scheduler ones included, and the command)
             and the submissions. A pending append opens the timeline. -->
        <div ref="foldsEl" class="folds">
          <template v-if="detail.plan">
            <button type="button" class="fold" :aria-expanded="paramsOpen" @click="paramsOpen = !paramsOpen">
              <v-icon size="14">{{ paramsOpen ? 'mdi-chevron-down' : 'mdi-chevron-right' }}</v-icon>
              <span>{{ t('cells.all_params') }}</span>
              <span v-if="!paramsOpen" class="fold-sum">{{ paramsSummary }}</span>
            </button>
            <PlanTable v-if="paramsOpen" class="fold-body" :plan="detail.plan" :command="detail.config?.command" />
          </template>
          <template v-if="stops.length">
            <button type="button" class="fold" :aria-expanded="timelineOpen" @click="timelineOpen = !timelineOpen">
              <v-icon size="14">{{ timelineOpen ? 'mdi-chevron-down' : 'mdi-chevron-right' }}</v-icon>
              <span>{{ t('plan.batches') }}</span>
              <span v-if="!timelineOpen" class="fold-sum">{{ timelineSummary }}</span>
            </button>
            <div v-if="timelineOpen" class="fold-body batches">
              <SubmissionTimeline :stops="stops" @focus="onStop" />
              <div v-if="focusDraft && draftNewCells.length" class="focus-hint text-caption text-on-surface-variant">
                {{ t('drafts.new_cells', { cells: draftNewCells.join(', ') }) }}
              </div>
              <div v-if="focusSeq" class="focus-hint text-caption text-on-surface-variant">
                {{ t('plan.batch_focused', { seq: focusSeq, n: cellDim.filter((d) => !d).length }) }}
                <button type="button" class="link" @click="focusSeq = 0">{{ t('plan.batch_unfocus') }}</button>
              </div>
            </div>
          </template>
        </div>

        <!-- W&B external link -->
        <div v-if="wandbProject" class="mt-4">
          <v-btn size="small" variant="tonal" :href="wandbProject.url" target="_blank"
            :title="wandbProject.exact ? wandbProject.url : t('job.wandb_no_entity')">
            <v-icon start size="16">mdi-chart-scatter-plot</v-icon>
            W&B
            <v-icon end size="14">mdi-open-in-new</v-icon>
          </v-btn>
        </div>
      </div>
    </div>

    <!-- Results = this job's views (each project view rendered against this
         job alone, when it has data); the raw record table stays as the last
         choice and is the whole tab when no view applies. -->
    <div v-else-if="tab === 'results'">
      <div v-if="jobViews.length || defaultViews.length" class="d-flex flex-wrap align-center ga-2 mb-3">
        <button v-if="defaultViews.length" type="button" class="view-pick" :class="{ on: pickedView === DEFAULT }" @click="pick(DEFAULT)">{{ t('views.default_views') }}</button>
        <button
          v-for="v in jobViews" :key="v.name" type="button" class="view-pick" :class="{ on: v.name === pickedView }"
          @click="pick(v.name)"
        >{{ v.title || v.name }}</button>
        <button type="button" class="view-pick" :class="{ on: pickedView === RAW }" @click="pick(RAW)">{{ t('views.raw_records') }}</button>
      </div>
      <template v-if="pickedView === DEFAULT">
        <DefaultViewBlock v-for="r in defaultViews" :key="r.name" :result="r" :project="props.project" :job-id="props.jobId" />
        <div class="text-caption text-on-surface-variant mt-4">{{ t('views.default_hint') }} <code>runq view --experiment {{ props.jobId.slice(0, 8) }} --spec</code></div>
      </template>
      <template v-else-if="pickedView && pickedView !== RAW">
        <ViewPanel :key="pickedView" :project="props.project" :name="pickedView" :jobs="[props.jobId]" :show-title="false">
          <template #custom="{ result }"><CustomView :project="props.project" :name="pickedView" :result="result" /></template>
          <template #charts="{ result, hidden }"><ViewCharts :project="props.project" :name="pickedView" :result="result" :jobs="[props.jobId]" :hidden="hidden" /></template>
        </ViewPanel>
        <router-link class="text-caption" :to="{ name: 'view', params: { project: props.project, name: pickedView } }">
          {{ t('views.open_across_jobs') }}
        </router-link>
      </template>
      <ResultsEmpty v-else-if="!jobViews.length && resultsQuery.data.value?.n === 0" :project="props.project" />
      <JobResultsCard
        v-else
        :res="resultsQuery.data.value ?? null"
        :loading="resultsQuery.isFetching.value"
        :error="resultsQuery.error.value ? String((resultsQuery.error.value as any)?.message ?? resultsQuery.error.value) : ''"
        :project="props.project"
      />
    </div>

    <JobCurves v-else-if="tab === 'curves'" :job-id="props.jobId" :active="isActiveJob" />

    <JobDataCard
      v-else
      :data-dir="detail.data_dir"
      :target="detail.job.target"
    />
  </div>

  <!-- 404: a mistyped or cleaned id — show it instead of spinning -->
  <v-card v-else-if="notFound" class="pa-8 text-center">
    <v-icon size="40" color="on-surface-variant" class="mb-3" style="opacity: 0.5"
      >mdi-file-question-outline</v-icon
    >
    <div class="text-h6 mb-1">{{ t('job.not_found', { id: props.jobId }) }}</div>
    <div v-if="prefixCandidates.length" class="mt-3">
      <div class="text-body-2 text-on-surface-variant mb-2">{{ t('common.did_you_mean') }}</div>
      <v-chip
        v-for="id in prefixCandidates"
        :key="id"
        class="ma-1 data-mono"
        size="small"
        :to="{ name: 'job-detail', params: { project: props.project, jobId: id } }"
      >{{ id }}</v-chip>
    </div>
    <v-btn class="mt-4" variant="tonal" color="primary" :to="{ name: 'project', params: { project: props.project } }">
      {{ t('common.back') }}
    </v-btn>
  </v-card>

  <div v-else class="d-flex justify-center pa-12">
    <v-progress-circular indeterminate color="primary" />
  </div>

  <!-- RQ-75: cross-generation rerun confirmation -->
</template>

<script setup lang="ts">
import { ref, computed, watch, nextTick, onMounted, onBeforeUnmount } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useConfigStore } from '@/stores/config'
import { usePreferences } from '@/composables/usePreferences'
import { useSnackbar } from '@/composables/useSnackbar'
import { useConfirm } from '@/composables/useConfirm'
import { useCancelling } from '@/composables/useCancelling'
import { useConnection } from '@/composables/useConnection'
import { useCellFlash } from '@/composables/useFailureWatch'
import { useJobDetailQuery, useJobResultsQuery, useJobActions, useJobDefaultViewsQuery } from '@/queries/useJobQueries'
import { jobCells, changesLine, inPlanOrder, type CellView } from '@/utils/jobCells'
import { useQueryClient } from '@tanstack/vue-query'
import { qk } from '@/queries/keys'
import { useTaskActions } from '@/queries/useTaskQueries'
import JobHeader from './JobHeader.vue'
import CellPanel from './CellPanel.vue'
import SubmissionTimeline, { type Stop } from './SubmissionTimeline.vue'
import JobResultsCard from './JobResultsCard.vue'
import JobDataCard from './JobDataCard.vue'
import { ApiError } from '@/apis/client'
import { jobsApi } from '@/apis/jobs'
import { resolveIdPrefix } from '@/utils/idPrefix'
import { useJobViewsQuery } from '@/queries/useViewQueries'
import { useDraftQuery, useDraftsQuery } from '@/queries/useDraftQueries'
import ViewPanel from '@/components/views/ViewPanel.vue'
import ViewCharts from '@/components/views/ViewCharts.vue'
import CustomView from '@/components/views/CustomView.vue'
import ResultsEmpty from './ResultsEmpty.vue'
import JobCurves from './JobCurves.vue'
import DefaultViewBlock from '@/components/views/DefaultViewBlock.vue'
import PlanTable from '@/components/PlanTable.vue'
import CellsTable from '@/components/CellsTable.vue'
import type { TaskView } from '@/types/api'
import { wandbProjectUrl } from '@/utils/wandbUrl'
import { useSeenFailures } from '@/composables/useSeenFailures'

const props = defineProps<{ project: string; jobId: string }>()
const router = useRouter()
const route = useRoute()
const config = useConfigStore()
const caps = computed(() => detail.value?.capabilities ?? config.capabilitiesFor(detail.value?.job.target))
const prefs = usePreferences()
const snack = useSnackbar()
const { t } = useI18n()
const { confirm: confirmDialog } = useConfirm()
const conn = useConnection()
// Actions need the daemon; while it is away say so where the click happened.
function offline(): boolean {
  if (conn.connected.value) return false
  snack.error(t('status.offline_action'))
  return true
}

// ── Server state: the query cache is the single source of truth. ──
// Responses land under their own key — a slow response for job A can
// never overwrite job B, and navigation cancels in-flight fetches.
const detailQuery = useJobDetailQuery(() => props.jobId)
const detail = computed(() => detailQuery.data.value ?? null)
// W&B project page from a run's real URL (host + entity), else base_url.
const wandbProject = computed(() => detail.value
  ? wandbProjectUrl(detail.value.tasks.map((task) => task.links?.wandb), detail.value.wandb?.base_url)
  : null)

// Tables show 8-char ids; a pasted short id 404s. Resolve it against the
// job list (one request, only on 404): a unique match replaces the URL,
// several are offered as "did you mean".
const notFound = computed(
  () => detailQuery.error.value instanceof ApiError && detailQuery.error.value.status === 404,
)
const prefixCandidates = ref<string[]>([])
watch(notFound, async (nf) => {
  prefixCandidates.value = []
  if (!nf) return
  const jobs = await jobsApi.list({ silent: true }).catch(() => [])
  const { match, candidates } = resolveIdPrefix(props.jobId, jobs.map((j) => j.id))
  if (match) {
    router.replace({ name: 'job-detail', params: { project: props.project, jobId: match }, query: route.query })
  } else {
    prefixCandidates.value = candidates
  }
}, { immediate: true })

const jobActions = useJobActions()
const taskActions = useTaskActions(() => props.jobId)
const { cancelling, prune, displayStatus } = useCancelling()

// Clear transient cancelling entries as fresh polls land.
watch(() => detail.value?.tasks, (tasks) => { if (tasks) prune(tasks) })
// Opening an experiment is looking at it: the overview stops asking.
const { markSeen } = useSeenFailures()
watch(() => detail.value?.job, (j) => { if (j) markSeen(j.id, j.finished_at) }, { immediate: true })

// ── Tabs: ?tab= is the shareable truth; replace (not push) so tab flips
// don't pollute back-button history. Older links (tasks / plan) mean cells. ──
const TABS = new Set(['cells', 'results', 'curves', 'data'])
const LEGACY_TABS: Record<string, string> = { tasks: 'cells', plan: 'cells' }
// Cells: each shows one version (pinned, else latest); its row reads that
// version's params and status.
const batches = computed(() => detail.value?.batches ?? [])
// in the backend plan's row order, so the per-row props line up with it
const cells = computed(() => inPlanOrder(jobCells(detail.value?.tasks ?? [], detail.value?.pinned), detail.value?.plan))
// A focused submission (its sN clicked) fades the cells it did not touch
// and says in words what it did to the others ("new in s8" / "rerun in
// s8"). A focused pending append
// (an open --into draft) tags each cell with what submitting would do.
const focusSeq = ref(0)
const focusDraft = ref('')
const draftsQuery = useDraftsQuery()
const intoDrafts = computed(() => (draftsQuery.data.value ?? []).filter((d) => d.into === props.jobId && d.status === 'open'))
const draftQuery = useDraftQuery(focusDraft)
const draftVerdict = computed(() => new Map((draftQuery.data.value?.append?.cells ?? []).map((c) => [c.run, c.class])))
const draftNewCells = computed(() => (draftQuery.data.value?.append?.cells ?? []).filter((c) => c.class === 'new').map((c) => c.run))
// The pending line up top: switch to cells, open the submissions, mark what
// the draft would touch and bring it into view.
const foldsEl = ref<HTMLElement | null>(null)
function showPendingDraft(id: string) {
  tab.value = 'cells'
  timelineOpen.value = true
  if (focusDraft.value !== id) toggleDraftFocus(id)
  nextTick(() => foldsEl.value?.scrollIntoView({ block: 'start', behavior: 'smooth' }))
}
function toggleDraftFocus(id: string) {
  focusDraft.value = focusDraft.value === id ? '' : id
  focusSeq.value = 0
}
watch(focusSeq, (s) => { if (s) focusDraft.value = '' })
const madeBy = (c: CellView) => c.versions.find((v) => (v.batch_seq ?? 1) === focusSeq.value)
const cellDim = computed(() => cells.value.map((c) => {
  if (focusDraft.value) return draftVerdict.value.get(c.name) !== 'new_version' && draftVerdict.value.get(c.name) !== 'rerun'
  return !!focusSeq.value && !madeBy(c)
}))
const cellAccent = computed(() => cells.value.map((c) => {
  if (focusDraft.value) return draftVerdict.value.has(c.name) && draftVerdict.value.get(c.name) !== 'skipped'
  return !!focusSeq.value && !!madeBy(c)
}))
const cellTags = computed(() => cells.value.map((c) => {
  if (focusDraft.value) {
    const verdict = draftVerdict.value.get(c.name)
    return verdict ? t('drafts.cell_' + verdict) : undefined
  }
  const made = focusSeq.value ? madeBy(c) : undefined
  return made ? t((made.version ?? 1) === 1 ? 'cells.new_in' : 'cells.rerun_in', { seq: focusSeq.value }) : undefined
}))
// ── Versions: the table's version column says which version a cell shows
// (vN/M, a pin when pinned); its hover says why that version was made.
// Pinning is done in the cell panel, where the versions are listed. ──
const qc = useQueryClient()
function whyOf(c: CellView): string {
  if (c.versions.length < 2) return ''
  const v = c.selected
  const note = batches.value.find((b) => b.seq === (v.batch_seq ?? 1))?.note
  return [`s${v.batch_seq ?? 1}`, note, changesLine(v.changes)].filter(Boolean).join(' · ')
}
async function pin(cell: string, taskId: string) {
  if (offline()) return
  try {
    await jobsApi.pinVersion(props.jobId, cell, taskId)
    await qc.invalidateQueries({ queryKey: qk.job(props.jobId) })
    void qc.invalidateQueries({ queryKey: ['views'] })
  } catch (e: any) {
    snack.error(e?.message || t('common.error'))
  }
}
// A submission said in words: which cells it made new and which it ran
// again ("2 new: a, b · 1 rerun: c").
function batchWhat(seq: number): string {
  const fresh: string[] = []
  const again: string[] = []
  for (const c of cells.value) {
    const v = c.versions.find((x) => (x.batch_seq ?? 1) === seq)
    if (!v) continue
    ;((v.version ?? 1) === 1 ? fresh : again).push(c.name)
  }
  const names = (xs: string[]) => xs.length > 3 ? `${xs.slice(0, 3).join(', ')}…` : xs.join(', ')
  const parts: string[] = []
  if (fresh.length) parts.push(t(seq === 1 ? 'plan.batch_new' : 'plan.batch_added', { n: fresh.length, cells: names(fresh) }))
  if (again.length) parts.push(t('plan.batch_rerun', { n: again.length, cells: names(again) }))
  return parts.join(' · ')
}
const shortDate = (ts: number) => new Date(ts * 1000).toLocaleString(undefined, { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })
const initialTab = LEGACY_TABS[String(route.query.tab)] ?? String(route.query.tab)
const tab = ref(TABS.has(initialTab) ? initialTab : 'cells')

const isActiveJob = computed(() => {
  const s = detail.value?.job.status
  return s === 'running' || s === 'submitting' || s === 'pending' || s === 'paused'
})

// Results: runq's default views (one block per section, laid out from what
// the records say) and the project's saved views; raw records stay one
// click away. A saved view is preselected (the researcher made it for
// this), else the default views.
const RAW = '__raw__'
const DEFAULT = '__default__'
const jobViewsQuery = useJobViewsQuery(() => props.project, () => props.jobId, () => detail.value?.metric_keys ?? [])
// Views filed under this experiment's section, plus the project-level ones.
const jobViews = computed(() => (jobViewsQuery.data.value ?? [])
  .filter((v) => !v.in_section || v.in_section === (detail.value?.job.section || 'unsorted')))
const defaultViewsQuery = useJobDefaultViewsQuery(() => props.jobId, () => tab.value === 'results', () => isActiveJob.value)
const defaultViews = computed(() => defaultViewsQuery.data.value?.views ?? [])
const pickedView = ref('')
const userPicked = ref(false)
function pick(name: string) { pickedView.value = name; userPicked.value = true }
// Default once the views are known (an empty list while loading must not
// pin "raw records"); a choice the user made is kept.
watch(() => [jobViews.value, defaultViews.value, jobViewsQuery.isFetched.value && defaultViewsQuery.isFetched.value] as const, ([vs, dv, fetched]) => {
  if (!fetched) return
  if (userPicked.value && (pickedView.value === RAW || (pickedView.value === DEFAULT && dv.length))) return
  if (vs.some((v) => v.name === pickedView.value)) return
  pickedView.value = vs[0]?.name ?? (dv.length ? DEFAULT : RAW)
}, { immediate: true })

watch(tab, (v) => {
  if ((route.query.tab ?? 'cells') !== v) router.replace({ query: { ...route.query, tab: v === 'cells' ? undefined : v } })
})
// A link to another tab of this same experiment (?tab=) switches it too.
watch(() => route.query.tab, (q) => {
  const v = LEGACY_TABS[String(q)] ?? String(q ?? 'cells')
  if (TABS.has(v) && v !== tab.value) tab.value = v
})

// Results wire is fetched only while its tab shows (heavy ingest), live
// while the job runs.
const resultsQuery = useJobResultsQuery(
  () => props.jobId,
  () => tab.value === 'results',
  () => isActiveJob.value,
)

// Params that differ between the experiment's cells (the versions each cell
// shows), scheduler-only ones left out — what the experiment compares. The
// Versions tab still gets every differing param, walltime included.
function varying(tasks: TaskView[], skip: Set<string> = new Set()): string[] {
  if (tasks.length < 2) return []
  const first = tasks[0].params || {}
  const out = new Set<string>()
  for (const task of tasks.slice(1)) {
    for (const [k, v] of Object.entries(task.params || {})) if (JSON.stringify(first[k]) !== JSON.stringify(v)) out.add(k)
    for (const k of Object.keys(first)) if (!(k in (task.params || {}))) out.add(k)
  }
  return [...out].filter((k) => !skip.has(k))
}
const comparedParams = computed(() => varying(cells.value.map((c) => c.selected), new Set(detail.value?.scheduler_params ?? [])))

// ── Metrics beside the cells: none until picked (the first logged key is
// rarely the one that matters), a few at most — each is a column; the
// picks are remembered per experiment. ──
const MAX_METRICS = 4
const metricMenu = ref(false)
const metricFilter = ref('')
const shownMetrics = computed(() => {
  const known = new Set(detail.value?.metric_keys ?? [])
  return prefs.getPreferredMetrics(props.jobId).filter((k) => known.has(k))
})
const metricChoices = computed(() => {
  const q = metricFilter.value.trim().toLowerCase()
  return (detail.value?.metric_keys ?? []).filter((k) => !q || k.toLowerCase().includes(q)).slice(0, 200)
})
// A pick past the limit replaces the oldest one.
function toggleMetric(k: string) {
  const now = shownMetrics.value
  prefs.setPreferredMetrics(props.jobId, now.includes(k) ? now.filter((x) => x !== k) : [...now, k].slice(-MAX_METRICS))
}
function clearMetrics() {
  metricMenu.value = false
  prefs.setPreferredMetrics(props.jobId, [])
}
watch(metricMenu, (open) => { if (!open) metricFilter.value = '' })

// ── Folded under the table: every parameter, and the submissions. ──
const paramsOpen = ref(false)
const timelineOpen = ref(false)
const paramsSummary = computed(() => {
  const p = detail.value?.plan
  if (!p) return ''
  return [
    p.columns.length ? t('cells.n_vary', { n: p.columns.length }) : '',
    p.fixed.length ? t('plan.n_same', { n: p.fixed.length }) : '',
    p.infra?.length ? t('plan.n_infra', { n: p.infra.length }) : '',
    p.scheduler.length - (p.infra?.length ?? 0) > 0 ? t('plan.n_sched', { n: p.scheduler.length - (p.infra?.length ?? 0) }) : '',
  ].filter(Boolean).join(' · ')
})
const timelineSummary = computed(() => {
  const last = batches.value[batches.value.length - 1]
  return [
    last ? t('cells.submissions_sum', { n: batches.value.length, when: shortDate(last.submitted_at) }) : '',
    intoDrafts.value.length ? t('drafts.pending_tag') : '',
  ].filter(Boolean).join(' · ')
})

// ── Submissions as timeline stops (a pending append is the next one) ──
const stops = computed<Stop[]>(() => [
  ...batches.value.map((b) => ({
    key: `s${b.seq}`, seq: b.seq, when: shortDate(b.submitted_at), what: batchWhat(b.seq),
    title: [b.note || b.name, b.command_changed ? `${t('plan.batch_command_changed')} ${b.command}` : ''].filter(Boolean).join('\n') || t('plan.batch_focus'),
    draft: b.draft_id, changed: !!b.command_changed, on: focusSeq.value === b.seq,
  })),
  ...intoDrafts.value.map((d, k) => ({
    key: d.id, seq: batches.value.length + 1 + k, when: t('drafts.pending_tag'), what: t('drafts.runs', d.rows),
    title: d.note || d.id, draft: d.id, pending: true, on: focusDraft.value === d.id,
  })),
])
// An append waiting to be submitted is the next stop: show the timeline.
watch(() => intoDrafts.value.length, (n) => { if (n) timelineOpen.value = true }, { immediate: true })
function onStop(key: string) {
  const seq = /^s(\d+)$/.exec(key)
  if (seq) { focusSeq.value = focusSeq.value === Number(seq[1]) ? 0 : Number(seq[1]); return }
  toggleDraftFocus(key)
}

// ── Cell details: ?cell=<name> unfolds a cell under its row (shareable,
// survives reload); clicking the open row folds it, ↑↓ move between cells,
// Esc closes. ──
const currentIndex = computed(() => cells.value.findIndex((c) => c.name === route.query.cell))
const currentCell = computed(() => (currentIndex.value >= 0 ? cells.value[currentIndex.value] : null))
function openCell(i: number) {
  if (i === currentIndex.value) { closeCell(); return }
  router.replace({ query: { ...route.query, cell: cells.value[i]?.name } })
}
function openCellNamed(name: string) {
  tab.value = 'cells'
  router.replace({ query: { ...route.query, tab: undefined, cell: name } })
}
function closeCell() {
  router.replace({ query: { ...route.query, cell: undefined } })
}
function onKey(e: KeyboardEvent) {
  if (tab.value !== 'cells' || !currentCell.value || e.metaKey || e.ctrlKey || e.altKey) return
  const el = e.target as HTMLElement | null
  if (el && (el.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(el.tagName))) return
  if (e.key === 'Escape') { closeCell(); return }
  const step = e.key === 'ArrowDown' ? 1 : e.key === 'ArrowUp' ? -1 : 0
  if (!step) return
  e.preventDefault()
  const next = Math.min(cells.value.length - 1, Math.max(0, currentIndex.value + step))
  if (next !== currentIndex.value) openCell(next)
}
onMounted(() => window.addEventListener('keydown', onKey))
onBeforeUnmount(() => window.removeEventListener('keydown', onKey))

// A cell whose shown version just turned failed flashes once.
const cellFlash = useCellFlash()
let lastStatus: Map<string, string> | null = null
watch(cells, (cs) => {
  const now = new Map(cs.map((c) => [c.name, c.selected.status]))
  if (lastStatus) for (const [name, st] of now) if (st === 'failed' && lastStatus.get(name) !== 'failed' && lastStatus.has(name)) cellFlash.flash(name)
  lastStatus = now
})

// ── Selection: tick cells, then kill their live versions at once. ──
const LIVE = new Set(['pending', 'submitting', 'running', 'unknown'])
const picked = ref<boolean[]>([])
watch(() => cells.value.map((c) => c.name).join('\n'), () => { picked.value = cells.value.map(() => false) }, { immediate: true })
const pickedCount = computed(() => picked.value.filter(Boolean).length)
const pickedLive = computed(() => cells.value
  .filter((_, i) => picked.value[i])
  .flatMap((c) => c.versions.filter((v) => LIVE.has(displayStatus(v)))))

async function killPicked() {
  const live = pickedLive.value
  if (!live.length || offline()) return
  const running = live.filter((v) => displayStatus(v) === 'running').length
  const ok = await confirmDialog({
    title: t('confirm.kill_cells_title', { n: live.length }),
    body: t('confirm.kill_cells_body', { running, queued: live.length - running }),
    confirmText: t('cells.kill_n', { n: live.length }),
    danger: true,
  })
  if (!ok) return
  const results = await Promise.allSettled(live.map((v) => taskActions.kill.mutateAsync(v.id)))
  const failed = results.filter((r) => r.status === 'rejected').length
  if (failed) snack.error(t('cells.kill_some_failed', { n: failed }))
  picked.value = cells.value.map(() => false)
}

// ── Actions: mutations own their invalidation; isPending drives the
// button loading/double-click guards. ──
const killing = computed(() => jobActions.kill.isPending.value)
const archiving = computed(() => jobActions.archive.isPending.value || jobActions.unarchive.isPending.value)
const refreshing = computed(() => jobActions.refresh.isPending.value)


async function killJob() {
  if (!detail.value || killing.value || offline()) return
  const counts = detail.value.job.tasks
  const ok = await confirmDialog({
    title: t('confirm.kill_job_title'),
    // unknown tasks are live work too (RQ-74) — the confirm must not
    // undercount what the kill will actually touch.
    body: t('confirm.kill_job_body', { n: counts.running + counts.pending + (counts.unknown ?? 0) }),
    confirmText: t('job.kill'),
    danger: true,
  })
  if (!ok) return
  jobActions.kill.mutateAsync(props.jobId)
    .then(() => snack.info(t('job.kill_requested')))
    .catch((e: any) => snack.error(e?.message || t('common.error')))
}

async function onKillTask(id: string) {
  if (offline()) return
  const v = detail.value?.tasks.find((task) => task.id === id)
  const label = v?.run_name ? `${v.run_name}@v${v.version ?? 1}` : id.slice(0, 8)
  const ok = await confirmDialog({
    title: t('confirm.kill_task_title'),
    body: t('confirm.kill_task_body', { id: label }),
    confirmText: t('job.kill'),
    danger: true,
  })
  if (!ok) return
  taskActions.kill.mutateAsync(id)
    .catch((e: any) => snack.error(e?.message || t('common.error')))
}

// Archiving is undoable, so it acts at once and offers Undo for a moment.
async function archiveJob() {
  try {
    await jobActions.archive.mutateAsync({ id: props.jobId, project: props.project })
    snack.undoable(t('archive.job_done'), () => void unarchiveJob())
  } catch (e: any) { snack.error(e?.message || t('common.error')) }
}

async function unarchiveJob() {
  try {
    await jobActions.unarchive.mutateAsync({ id: props.jobId, project: props.project })
    snack.success(t('archive.job_back'))
  } catch (e: any) { snack.error(e?.message || t('common.error')) }
}

// Manual reconcile (poll-model backends): forces the backend to re-read
// external sources; isPending doubles as the double-click guard.
function onRefresh() {
  if (refreshing.value) return
  jobActions.refresh.mutateAsync(props.jobId)
    .catch(() => snack.error(t('common.error')))
}

function onClickTask(id: string) {
  router.push({ name: 'task-detail', params: { project: props.project, jobId: props.jobId, taskId: id } })
}
</script>

<style scoped>
.cells-main { min-width: 0; }
.pending-line {
  display: flex; align-items: center; gap: 6px; margin: -4px 0 10px; font-size: var(--fs-base);
  color: rgb(var(--v-theme-on-surface-variant));
}
.pending-open { background: none; border: none; padding: 0; cursor: pointer; color: inherit; font-size: inherit; text-align: left; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.pending-open:hover { color: rgb(var(--v-theme-on-surface)); }
.pending-note { opacity: 0.85; }
.pending-review { flex: none; font-size: var(--fs-meta); }
.pick-bar {
  display: flex; align-items: center; gap: 8px; margin-bottom: 6px;
  font-size: var(--fs-base); color: rgb(var(--v-theme-on-surface-variant));
}
.pick-bar .kill { color: rgb(var(--v-theme-error)); }
.batches { display: flex; flex-direction: column; gap: 2px; font-size: var(--fs-meta); }
.folds { display: flex; flex-direction: column; gap: 6px; margin-top: 14px; }
.fold {
  display: flex; align-items: center; gap: 6px; max-width: 100%; padding: 0; border: none; background: none;
  cursor: pointer; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); text-align: left;
}
.fold:hover { color: rgb(var(--v-theme-on-surface)); }
.fold > span:not(.fold-sum), .fold > .v-icon { flex: none; white-space: nowrap; }
.fold-sum { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; opacity: 0.8; }
.fold-body { margin: 2px 0 10px 20px; }
.focus-hint { margin-top: 4px; }
.metric-pick { display: flex; justify-content: flex-end; margin-bottom: 4px; }
.metric-btn {
  display: inline-flex; align-items: center; gap: 4px; max-width: 60%; padding: 2px 8px; border-radius: var(--radius-sm);
  background: none; border: none; cursor: pointer; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant));
}
.metric-btn span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.metric-btn:hover { color: rgb(var(--v-theme-on-surface)); background: rgb(var(--v-theme-on-surface), 0.05); }
.focus-hint .link { background: none; border: none; padding: 0 0 0 6px; cursor: pointer; color: rgb(var(--v-theme-primary)); font-size: inherit; }
.view-pick {
  font-size: var(--fs-base); padding: 3px 12px; border-radius: 999px; cursor: pointer; background: none;
  color: rgb(var(--v-theme-on-surface)); border: 0.5px solid rgb(var(--v-theme-outline-variant));
}
.view-pick.on { background: rgb(var(--v-theme-on-surface), 0.08); border-color: rgb(var(--v-theme-on-surface), 0.3); }
</style>
