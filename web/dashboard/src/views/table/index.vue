<template>
  <div v-if="table" class="table-page">
    <header class="page-head">
      <div class="lead">
        <h1>{{ table.name }}<TagChips :tags="table.tags" class="ml-2" /></h1>
        <div v-if="table.description" class="desc">{{ table.description }}</div>
        <div class="meta">
          <button type="button" class="id" :title="t('common.copy')" @click="copyId">{{ table.id }}</button>
          <span v-if="table.flow !== table.name">· {{ table.flow }}</span>
        </div>
      </div>
    </header>

    <!-- One submission is one full set of data: the flow run picked here is
         what the results and curves read. -->
    <div v-if="shownRun" class="source">
      <span class="key">{{ t('table.source') }}</span>
      <v-menu location="bottom start" max-height="400">
        <template #activator="{ props: menu }">
          <button v-bind="menu" type="button" class="select main" :disabled="selecting">#{{ shownRun.seq }} · {{ shortDate(shownRun.created_at) }}<span class="caret">▾</span></button>
        </template>
        <div class="sources" role="listbox">
          <div v-for="f in table.flow_runs" :key="f.id" class="option" :class="{ on: f.id === shownRun.id }" role="option" :aria-selected="f.id === shownRun.id">
            <button type="button" class="pick" @click="choose(f.id)">
              <span class="tick">{{ f.id === shownRun.id ? '✓' : '' }}</span>#{{ f.seq }} · {{ shortDate(f.created_at) }}
            </button>
            <router-link :to="graphOf(f.id)">{{ t('graph.title') }} ↗</router-link>
          </div>
        </div>
      </v-menu>
      <router-link class="graph-link" :to="graphOf(shownRun.id)">{{ t('graph.title') }} ↗</router-link>
    </div>

    <nav class="tabs" role="tablist">
      <button v-for="k in TABS" :key="k" type="button" role="tab" class="tab" :class="{ on: tab === k }" :aria-selected="tab === k" @click="setTab(k)">
        {{ t('table.tab_' + k) }}<span v-if="k === 'cells'" class="n">{{ table.cells.length }}</span>
      </button>
    </nav>

    <template v-if="tab === 'cells'">
      <div v-if="table.cells.length > 1" class="source">
        <span class="key">{{ t('table.baseline') }}</span>
        <v-menu location="bottom start" max-height="400">
          <template #activator="{ props: menu }">
            <button v-bind="menu" type="button" class="select">{{ cellText(baseline) }}<span class="caret">▾</span></button>
          </template>
          <v-list density="compact">
            <v-list-item v-for="c in table.cells" :key="c.id" :active="c.ordinal === baseline?.ordinal" @click="setBaseline(c.ordinal)">
              <v-list-item-title class="text-body-2">{{ cellText(c) }}</v-list-item-title>
            </v-list-item>
          </v-list>
        </v-menu>
      </div>
      <div class="box">
        <AblationTable :rows="rows" :columns="columns" :baseline="table.cells.length > 1 ? baseline?.ordinal : undefined" max-height="min(62vh, 720px)" />
      </div>
      <div class="box fold">
        <button type="button" class="fold-head" :aria-expanded="paramsOpen" @click="paramsOpen = !paramsOpen">
          <span class="caret">{{ paramsOpen ? '▾' : '▸' }}</span><b>{{ t('cells.all_params') }}</b>
          <span class="key">{{ paramsSummary }}</span>
        </button>
        <AllParams v-if="paramsOpen" :command="template" :same="same" :runs="shownRuns" :use="sample.data.value?.param_use" />
      </div>
    </template>

    <TableResults v-else-if="tab === 'results'" :key="dataKey" :table="table" :live="live" />
    <TableCurves v-else-if="tab === 'curves'" :key="dataKey" :table-id="table.id" :active="live" />
    <TableFiles v-else :key="dataKey" :cells="fileCells" />
  </div>

  <div v-else-if="notFound" class="nothing">
    <ChibiMascot :size="64" mood="sad" class="mb-2" />
    <div>{{ t('table.not_found', { id: tableId }) }}</div>
    <router-link :to="{ name: 'project', params: { project } }">{{ project }}</router-link>
  </div>
  <div v-else-if="query.isError.value" class="nothing">
    <div>{{ t('table.load_failed') }}</div>
    <button type="button" class="ghost-btn" @click="query.refetch()">{{ t('common.retry') }}</button>
  </div>
  <v-skeleton-loader v-else type="article, table" />
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { useQueryClient } from '@tanstack/vue-query'
import { tablesApi } from '@/apis/tables'
import { ApiError } from '@/apis/client'
import { isLive, useFlowRunQuery } from '@/queries/useFlowRunQueries'
import { useRunQuery } from '@/queries/useRunQueries'
import { useTableQuery } from '@/queries/useTableQueries'
import { qk, viewsOfTable } from '@/queries/keys'
import { useConnection } from '@/composables/useConnection'
import { useSnackbar } from '@/composables/useSnackbar'
import AblationTable from '@/components/AblationTable.vue'
import ChibiMascot from '@/components/ChibiMascot.vue'
import TagChips from '@/components/TagChips.vue'
import { ablationColumns, cellLabel } from '@/utils/ablation'
import { shortDate } from '@/utils/relativeTime'
import type { CellView } from '@/types/api'
import AllParams from './AllParams.vue'
import TableCurves from './TableCurves.vue'
import TableFiles from './TableFiles.vue'
import TableResults from './TableResults.vue'

/** A table (/projects/p/ex-…): which ablations it holds, and the data of
 *  the flow run picked as its source. No run states here. */
const props = defineProps<{ project: string; tableId: string }>()
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const qc = useQueryClient()
const snack = useSnackbar()
const conn = useConnection()

const query = useTableQuery(() => props.tableId)
const table = computed(() => query.data.value ?? null)
const notFound = computed(() => query.error.value instanceof ApiError && query.error.value.status === 404)

// ── Tabs (?tab=) ──
const TABS = ['cells', 'results', 'curves', 'files'] as const
type Tab = (typeof TABS)[number]
const tab = computed<Tab>(() => TABS.find((k) => k === route.query.tab) ?? 'cells')
function setTab(k: Tab) { void router.replace({ query: { ...route.query, tab: k === 'cells' ? undefined : k } }) }

// ── Data source: a flow run; none picked means the latest. ──
const latest = computed(() => table.value?.flow_runs[0])
const shownRun = computed(() => table.value?.flow_runs.find((f) => f.id === table.value?.selected_flow_run) ?? latest.value)
// Results and curves follow the source while it runs.
const live = computed(() => !!shownRun.value && isLive(shownRun.value))
const graphOf = (id: string) => ({ name: 'flow-run', params: { project: props.project, flowRunId: id } })
const selecting = ref(false)
const dataKey = computed(() => `${props.tableId}/${shownRun.value?.id ?? ''}`)

/** The latest is chosen by choosing nothing, so the next submission shows. */
const pickOf = (id: string) => (id === latest.value?.id ? '' : id)
async function select(pick: string) {
  selecting.value = true
  try {
    await tablesApi.select(props.tableId, pick)
    await qc.invalidateQueries({ queryKey: qk.table(props.tableId) })
    void qc.invalidateQueries({ predicate: viewsOfTable(props.tableId) })
  } finally { selecting.value = false }
}
async function choose(id: string) {
  const before = table.value?.selected_flow_run ?? ''
  const next = pickOf(id)
  if (next === before) return
  if (!conn.connected.value) { snack.error(t('status.offline_action')); return }
  const f = table.value?.flow_runs.find((x) => x.id === id)
  try {
    await select(next)
    snack.undoable(t('table.source_set', { run: `#${f?.seq} · ${f ? shortDate(f.created_at) : ''}` }), () => {
      select(before).catch((e: any) => snack.error(e?.message || t('common.error')))
    })
  } catch (e: any) { snack.error(e?.message || t('common.error')) }
}
// Coming from a graph's table card (?run=fr-…): show that flow run's data.
watch([table, () => route.query.run], ([tb, run]) => {
  if (!tb || typeof run !== 'string') return
  void router.replace({ query: { ...route.query, run: undefined } })
  if (tb.flow_runs.some((f) => f.id === run)) void choose(run)
}, { immediate: true })

// ── Cells ──
const all = computed(() => ablationColumns(table.value?.cells ?? []))
const columns = computed(() => all.value.columns)
const same = computed(() => all.value.same)
// The baseline picked here is a way of reading (?base=), not stored.
const baseline = computed<CellView | undefined>(() => {
  const cells = table.value?.cells ?? []
  const want = Number(route.query.base) || Number(table.value?.baseline_cell?.slice(1))
  return cells.find((c) => c.ordinal === want) ?? cells[0]
})
function setBaseline(n: number) {
  const own = Number(table.value?.baseline_cell?.slice(1)) === n
  void router.replace({ query: { ...route.query, base: own ? undefined : String(n) } })
}
const rows = computed(() => {
  const cells = table.value?.cells ?? [], b = baseline.value
  return b ? [b, ...cells.filter((c) => c !== b)] : cells
})
function cellText(c?: CellView): string {
  if (!c) return ''
  const label = cellLabel(c.params, columns.value.slice(0, 4))
  return label ? `#${c.ordinal} · ${label}` : `#${c.ordinal}`
}
const fileCells = computed(() => (table.value?.cells ?? []).flatMap((c) => (c.shown ?? []).slice(0, 1).map((run) => ({
  ordinal: c.ordinal, run, label: cellLabel(c.params, columns.value),
}))))

// ── All params: read off the runs the table shows, when opened. ──
const paramsOpen = ref(false)
const sourceDetail = useFlowRunQuery(() => (tab.value === 'cells' || live.value ? shownRun.value?.id ?? '' : ''))
const shownRuns = computed(() => {
  const by = new Map((sourceDetail.data.value?.runs ?? []).map((r) => [r.id, r]))
  return (table.value?.cells ?? []).flatMap((c) => {
    const run = by.get(c.shown?.[0] ?? '')
    return run ? [{ ordinal: c.ordinal, run }] : []
  })
})
const sample = useRunQuery(() => (paramsOpen.value ? baseline.value?.shown?.[0] ?? '' : ''))
const template = computed(() => {
  const shown = baseline.value?.shown?.[0]
  return baseline.value?.versions?.find((v) => shown && v.runs.includes(shown))?.template
})
const paramsSummary = computed(() => [
  t('plan.command'),
  same.value.length ? t('plan.n_same', { n: same.value.length }) : '',
  t('plan.scheduler'),
].filter(Boolean).join(' · '))

// A source that moved on: its table may show new runs.
watch(() => sourceDetail.data.value?.flow_run.status, (now, was) => { if (was && now !== was) void qc.invalidateQueries({ queryKey: qk.table(props.tableId) }) })

async function copyId() {
  try { await navigator.clipboard.writeText(props.tableId); snack.success(t('common.copied')) } catch { snack.error(t('common.error')) }
}
</script>

<style scoped>
.table-page { display: flex; flex-direction: column; gap: 16px; }
.desc { margin-top: 4px; max-width: 72ch; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.id { border: none; background: none; padding: 0; cursor: pointer; font-family: var(--font-mono); font-size: var(--fs-micro); color: inherit; }
.id:hover { color: rgb(var(--v-theme-on-surface)); }
.source { display: flex; align-items: center; flex-wrap: wrap; gap: 8px 12px; font-size: var(--fs-meta); }
.key { color: rgb(var(--v-theme-on-surface-variant)); }
.select {
  display: inline-flex; align-items: center; gap: 8px; height: 32px; max-width: 100%; padding: 0 12px; cursor: pointer; white-space: nowrap;
  border: 1px solid rgb(var(--v-theme-on-surface), 0.18); border-radius: var(--radius); background: rgb(var(--v-theme-surface));
  color: rgb(var(--v-theme-on-surface)); font-family: inherit; font-size: var(--fs-meta); font-variant-numeric: tabular-nums; overflow: hidden; text-overflow: ellipsis;
}
.select.main { border: 1.5px solid rgb(var(--v-theme-primary)); }
.select:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); outline-offset: 1px; }
.tab .n { margin-left: 5px; font-variant-numeric: tabular-nums; }
.caret { color: rgb(var(--v-theme-on-surface-variant)); }
.graph-link { color: rgb(var(--v-theme-on-surface)); text-underline-offset: 2px; }
.sources {
  width: 340px; max-width: 92vw; padding: 6px; border-radius: var(--radius-lg); border: 1px solid rgb(var(--v-theme-outline-variant));
  background: rgb(var(--v-theme-surface)); overflow-y: auto; font-size: var(--fs-meta);
}
.option { display: flex; align-items: center; border-radius: var(--radius); padding-right: 10px; }
.option:hover { background: rgb(var(--v-theme-on-surface), 0.04); }
.option.on { background: rgb(var(--v-theme-on-surface), 0.08); }
.option .pick {
  flex: 1; display: flex; align-items: center; gap: 10px; padding: 8px 10px; border: none; background: none; cursor: pointer; text-align: left;
  font: inherit; color: rgb(var(--v-theme-on-surface)); font-variant-numeric: tabular-nums;
}
.option .tick { width: 14px; }
.option a { color: rgb(var(--v-theme-on-surface-variant)); text-underline-offset: 2px; }
.box { border: 1px solid rgb(var(--v-theme-outline-variant)); border-radius: var(--radius-lg); background: rgb(var(--v-theme-surface)); padding: 0 8px 4px; }
.box.fold { padding: 0; }
.fold-head {
  display: flex; align-items: center; gap: 10px; width: 100%; padding: 10px 14px; border: none; background: none; cursor: pointer; text-align: left;
  font-family: inherit; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface));
}
.fold-head b { font-weight: 500; }
</style>
