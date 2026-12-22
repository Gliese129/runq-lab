<template>
  <div class="raw">
    <div v-if="lossNotes.length" class="loss">
      <div v-for="note in lossNotes" :key="note">! {{ note }}</div>
    </div>

    <div v-if="error" class="pa-6 text-caption text-error">{{ error }}</div>

    <!-- Empty: the contract is the hint — this is how records appear -->
    <div v-else-if="res && res.n === 0" class="pa-8 text-center">
      <div class="text-body-2 text-on-surface-variant mb-2">{{ t('results.empty_title') }}</div>
      <code class="text-caption font-mono">runq.record({loss: 0.5}, model="base", step=100)</code>
      <div class="text-caption text-on-surface-variant mt-2">{{ t('results.empty_hint') }}</div>
    </div>

    <template v-else-if="res && series.length">
      <div class="bar">
        <div class="seg" role="group">
          <button type="button" :class="{ on: view === 'table' && !all }" @click="show('table', false)">{{ t('results.latest') }}</button>
          <button type="button" :class="{ on: view === 'table' && all }" @click="show('table', true)">{{ t('results.all_n', { n: res.parsed }) }}</button>
          <button v-if="res.schema.x_axes.length" type="button" :class="{ on: view === 'chart' }" @click="view = 'chart'">{{ t('results.view_chart') }}</button>
        </div>
        <template v-if="view === 'table'">
          <v-switch v-model="deltaOn" density="compact" hide-details color="primary" class="delta" :label="t('results.delta_vs_base')" />
          <template v-if="deltaOn">
            <v-select v-model="baseKey" :items="baseRowItems" density="compact" hide-details variant="outlined" class="base" :label="t('results.base_row')" />
            <v-select v-if="baseStepItems.length" v-model="baseX" :items="baseStepItems" density="compact" hide-details variant="outlined" class="base" :label="t('results.base_step')" />
          </template>
          <v-spacer />
          <PinHeadButton />
          <v-btn size="small" variant="text" @click="copyMarkdown"><v-icon start size="14">mdi-language-markdown</v-icon>{{ t('results.copy_md') }}</v-btn>
        </template>
        <template v-else>
          <v-spacer />
          <div v-if="res.schema.x_axes.length > 1" class="seg" role="group">
            <button v-for="x in res.schema.x_axes" :key="x" type="button" :class="{ on: chartX === x }" @click="chartX = x">{{ x }}</button>
          </div>
          <v-btn size="small" variant="text" @click="copyImage"><v-icon start size="14">mdi-image-outline</v-icon>{{ t('results.copy_png') }}</v-btn>
        </template>
      </div>

      <template v-if="view === 'table'">
        <div v-if="labels.length > 1 || layout.changed.value" class="grouping">
          <GroupBar v-if="labels.length > 1" :layout="layout" :label="labelName" />
          <button v-if="layout.changed.value" type="button" class="more" @click="layout.reset()">{{ t('results.reset_layout') }}</button>
        </div>
        <HeadTable>
          <table ref="table" class="rt" :class="{ sized: layout.widths.value }" :style="layout.tableStyle.value">
            <colgroup v-if="layout.widths.value"><col v-for="c in columnIds" :key="c" :style="{ width: layout.widthOf(c) + 'px' }"></colgroup>
            <thead>
              <tr>
                <th
                  v-for="n in labels" :key="n" class="fit">{{ labelName(n) }}<ColGrip @start="layout.startResize('k:' + n, $event)" @auto="layout.autoWidths()" /></th>
                <th v-for="x in res.schema.x_axes" :key="x" class="r fit">{{ x }}<ColGrip @start="layout.startResize('x:' + x, $event)" @auto="layout.autoWidths()" /></th>
                <th v-for="c in metrics" :key="c" class="v">
                  <button type="button" class="th-sort-btn" :title="t('results.flip_dir')" @click="cycleDir(c)">{{ c }}{{ dirs[c] === 'min' ? ' ↓' : dirs[c] === 'max' ? ' ↑' : '' }}</button><ColGrip @start="layout.startResize('v:' + c, $event)" @auto="layout.autoWidths()" />
                </th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(row, ri) in shownRows" :key="row.idx" :class="{ lead: ri > 0 && !repeated(ri, Math.max(0, labels.length - 2)), top: ri > 0 && labels.length > 2 && !repeated(ri, 0) }">
                <td v-for="(n, li) in labels" :key="n" class="key">
                  <template v-if="!repeated(ri, li)">{{ row.labels[n] || '—' }}</template>
                  <span v-if="li === labels.length - 1 && deltaOn && row.idx === baseIdx" class="chip">{{ t('results.base_chip') }}</span>
                </td>
                <td
                  v-for="x in res.schema.x_axes" :key="x" class="r x" :class="{ behind: row.behind }"
                  :title="row.behind ? t('results.behind_at', { x: row.atX }) : undefined"
                >{{ row.xs[x] === null ? '—' : fullNumber(row.xs[x]!) }}</td>
                <td v-for="(c, ci) in metrics" :key="c" class="v" :class="cellClass(row, ri, c)" :title="cells[ci][ri]?.full">
                  <template v-if="cells[ci][ri]">
                    <template v-if="comparing(row)">{{ deltaText(row, c) }}</template>
                    <template v-else>
                      <NumCell v-if="nums[ci][ri]" :num="nums[ci][ri]!" />
                      <div v-if="cells[ci][ri]!.stats" class="stats">{{ cells[ci][ri]!.stats }}</div>
                    </template>
                  </template>
                  <span v-else class="none">—</span>
                </td>
              </tr>
            </tbody>
          </table>
        </HeadTable>
        <button v-if="rows.length > shownRows.length" type="button" class="more" @click="unfolded = true">{{ t('results.show_rest', { n: rows.length - shownRows.length }) }}</button>
      </template>

      <div v-else>
        <div v-if="metrics.length > 1" class="seg mb-2" role="group">
          <button v-for="m in metrics" :key="m" type="button" :class="{ on: chartMetric === m }" @click="chartMetric = m">{{ m }}</button>
        </div>
        <ResultsChart ref="chartRef" :series="lines" :x-title="chartX" :metric="chartMetric" />
      </div>

      <div class="foot">
        <template v-if="view === 'table'">{{ t(all ? 'results.note_all' : 'results.note_latest') }} · {{ t('results.note_stats') }} · </template>{{ t('results.updated', { when: updatedText }) }}
      </div>
    </template>

    <div v-else-if="loading" class="d-flex justify-center pa-8">
      <v-progress-circular indeterminate color="primary" size="20" />
    </div>
  </div>
</template>

<script setup lang="ts">
// The records as written: a row per series (cell × section × condition …)
// at its latest record, or every record. A metric is one column, its
// statistics under the value. The better direction is declared by a header
// click, never guessed; Δ compares with a picked record.
import { ref, computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import ColGrip from '@/components/ColGrip.vue'
import GroupBar from '@/components/GroupBar.vue'
import HeadTable from '@/components/HeadTable.vue'
import NumCell from '@/components/NumCell.vue'
import PinHeadButton from '@/components/PinHeadButton.vue'
import { fullNumber } from '@/components/views/viewFormat'
import { useSnackbar } from '@/composables/useSnackbar'
import { useTableLayout } from '@/composables/useTableLayout'
import { regroup } from '@/utils/regroup'
import { alignNumbers, shortNumber, unitText } from '@/utils/numText'
import type { JobResultsResponse } from '@/types/api'
import ResultsChart from './ResultsChart.vue'
import {
  bestIndex, chartSeries, labelColumns, metricColumns, metricsAt, primaryX, resolveBaseIdx, resultsMarkdown,
  seriesLabel, seriesOf, tableRows, valueText, xOptions, type ResultRow,
} from './resultsView'

const props = defineProps<{
  res: JobResultsResponse | null
  loading: boolean
  error: string
  /** run id → what its cell is called */
  cellNames: Record<string, string>
  /** what its layout is remembered under */
  layoutId: string
}>()

const { t, locale } = useI18n()
const snack = useSnackbar()

const view = ref<'table' | 'chart'>('table')
const all = ref(false)
function show(v: 'table' | 'chart', every: boolean) { view.value = v; all.value = every }

const series = computed(() => (props.res ? seriesOf(props.res, (run) => props.cellNames[run] ?? run) : []))
const ownLabels = computed(() => labelColumns(series.value))
const metrics = computed(() => (props.res ? metricColumns(props.res) : []))
const table = ref<HTMLTableElement>()
const columnIds = computed(() => [...labels.value.map((n) => 'k:' + n), ...(props.res?.schema.x_axes ?? []).map((x) => 'x:' + x), ...metrics.value.map((c) => 'v:' + c)])
const layout = useTableLayout({ id: () => props.layoutId, table, columns: () => columnIds.value, keys: () => ownLabels.value })
/** Grouped by the reader's order of the labels, else as written. */
const labels = computed(() => layout.order.value)
const labelName = (n: string) => (n === 'cell' ? t('results.run_col') : n)
const rows = computed(() => {
  const own = props.res ? tableRows(props.res, series.value, all.value) : []
  return layout.reordered.value ? regroup(own, labels.value, (r, n) => r.labels[n]) : own
})
// A per-question axis makes thousands of rows; they come when asked for.
const ROWS = 200
const unfolded = ref(false)
const shownRows = computed(() => (unfolded.value ? rows.value : rows.value.slice(0, ROWS)))

/** Leading labels print once down a block. */
function repeated(ri: number, li: number): boolean {
  if (ri === 0) return false
  const prev = shownRows.value[ri - 1].labels, cur = shownRows.value[ri].labels
  return labels.value.slice(0, li + 1).every((n) => prev[n] === cur[n])
}

const cells = computed(() => metrics.value.map((c) => shownRows.value.map((r) => valueText(props.res!, r, c))))
const nums = computed(() => cells.value.map((col) => alignNumbers(col.map((v) => v?.text ?? ''))))

// Known loss travels with the data.
const lossNotes = computed(() => {
  const r = props.res
  if (!r) return []
  const notes: string[] = []
  if (r.skipped > 0) notes.push(t('results.skipped_n', { n: r.skipped }))
  if (r.truncated) notes.push(t('results.truncated'))
  for (const [name, ax] of Object.entries(r.schema.axes)) {
    if (ax.nulled) notes.push(t('results.nulled_axis', { axis: name, n: ax.nulled }))
  }
  return notes
})

const updatedText = computed(() => (props.res?.updated_at ? new Date(props.res.updated_at * 1000).toLocaleString(locale.value) : '—'))

// ── Better direction, declared by the reader: undeclared → higher → lower.
// Undeclared columns get no best mark and no Δ colour.
const dirs = ref<Record<string, 'min' | 'max' | undefined>>({})
function cycleDir(c: string) {
  const was = dirs.value[c]
  dirs.value = { ...dirs.value, [c]: was === undefined ? 'max' : was === 'max' ? 'min' : undefined }
}
const bests = computed(() => Object.fromEntries(metrics.value.map((c) => [c, dirs.value[c] ? bestIndex(rows.value, c, dirs.value[c]!) : -1])))

// ── Δ vs base: kept as (series, x), resolved to a record on every poll. ──
const deltaOn = ref(false)
const baseKey = ref<string | null>(null)
const baseX = ref<number | null>(null)
const baseRowItems = computed(() => series.value.map((s) => ({ title: seriesLabel(s, labels.value) || '—', value: s.key })))
const baseStepItems = computed(() => {
  const s = series.value.find((v) => v.key === baseKey.value)
  return props.res && s ? xOptions(props.res, s).map((o) => ({ title: `${primaryX(props.res!)} ${o.xv}`, value: o.xv })) : []
})
watch([deltaOn, series], () => {
  if (deltaOn.value && !series.value.some((s) => s.key === baseKey.value)) baseKey.value = series.value[0]?.key ?? null
})
watch(baseKey, () => { baseX.value = baseStepItems.value[baseStepItems.value.length - 1]?.value ?? null })
const baseIdx = computed(() => (props.res && baseKey.value !== null ? resolveBaseIdx(props.res, series.value, baseKey.value, baseX.value) : null))
const baseMetrics = computed(() => (props.res && baseIdx.value !== null ? metricsAt(props.res, baseIdx.value) : null))
const comparing = (row: ResultRow) => deltaOn.value && !!baseMetrics.value && row.idx !== baseIdx.value

/** Blue/orange for a declared direction, never the status colours. */
function verdict(row: ResultRow, c: string): 'better' | 'worse' | '' {
  const v = row.metrics[c], b = baseMetrics.value?.[c], dir = dirs.value[c]
  if (!dir || v == null || b == null || v === b) return ''
  return (dir === 'min' ? v < b : v > b) ? 'better' : 'worse'
}
function deltaText(row: ResultRow, c: string): string {
  const v = row.metrics[c], b = baseMetrics.value?.[c]
  if (v == null || b == null) return '—'
  // 0.725 - 0.7 is 0.025000000000000022 in binary: drop the noise.
  const d = Number((v - b).toPrecision(12))
  const pct = props.res?.schema.units?.[c] === 'pct'
  const size = shortNumber(unitText(Math.abs(d), props.res?.schema.units?.[c]).replace('%', '')) + (pct ? '%' : '')
  return `${{ better: '▲ ', worse: '▼ ', '': '' }[verdict(row, c)]}${d >= 0 ? '+' : '−'}${size}`
}
function cellClass(row: ResultRow, ri: number, c: string): string {
  if (!comparing(row)) return bests.value[c] === ri ? 'best' : ''
  const v = verdict(row, c)
  return v ? `delta-${v}` : ''
}

async function copyMarkdown() {
  if (!props.res) return
  try {
    await navigator.clipboard.writeText(resultsMarkdown(props.res, rows.value, labels.value, metrics.value, dirs.value))
    snack.success(t('common.copied'))
  } catch { snack.error(t('common.error')) }
}

// ── Chart ──
const chartRef = ref<InstanceType<typeof ResultsChart>>()
async function copyImage() {
  if (await chartRef.value?.copyPng()) snack.success(t('common.copied'))
  else snack.error(t('common.error'))
}
const chartMetric = ref('')
const chartX = ref('')
watch(() => props.res, (r) => {
  if (!r) return
  if (!metrics.value.includes(chartMetric.value)) chartMetric.value = metrics.value[0] ?? ''
  if (!r.schema.x_axes.includes(chartX.value)) chartX.value = r.schema.x_axes[0] ?? ''
}, { immediate: true })
const lines = computed(() => (props.res ? chartSeries(props.res, series.value, chartMetric.value, chartX.value) : [])
  .map((s) => ({ label: seriesLabel(s, labels.value) || s.labels.cell, points: s.points })))
</script>

<style scoped>
.loss { padding-bottom: 8px; font-size: var(--fs-meta); color: rgb(var(--v-theme-warning)); }
.bar { display: flex; align-items: center; flex-wrap: wrap; gap: 8px 16px; min-height: 40px; margin-bottom: 8px; }
.seg { display: inline-flex; flex-wrap: wrap; gap: 2px; padding: 2px; border-radius: var(--radius); background: rgb(var(--v-theme-on-surface), 0.06); }
.seg button { padding: 3px 10px; border: none; border-radius: var(--radius-sm); background: none; cursor: pointer; font: inherit; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.seg button:hover { color: rgb(var(--v-theme-on-surface)); }
.seg button.on { background: rgb(var(--v-theme-surface)); color: rgb(var(--v-theme-on-surface)); }
.grouping { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 16px; margin-bottom: 8px; }
.grouping .more { margin: 0; }
.delta { flex: none; }
.base { flex: 0 1 240px; min-width: 160px; }
.rt { border-collapse: separate; border-spacing: 0; width: 100%; background: rgb(var(--v-theme-surface)); font-size: var(--fs-meta); font-variant-numeric: tabular-nums; }
.rt th, .rt td { padding: 5px 14px; white-space: nowrap; text-align: left; vertical-align: top; }
.rt th {
  padding-block: 4px; font-size: var(--fs-micro); font-weight: 500; color: rgb(var(--v-theme-on-surface-variant));
  background: rgb(var(--v-theme-surface)); border-bottom: 0.5px solid rgb(var(--v-theme-outline-variant));
}
.rt .r { text-align: right; }
.rt .v { text-align: center; }
.rt .fit { width: 1%; }
.rt th { position: relative; }
.rt.sized th, .rt.sized td { overflow: hidden; text-overflow: ellipsis; }
.rt td { border-bottom: 0.5px solid rgb(var(--v-theme-outline-variant), 0.35); }
.rt tr.lead td { border-top: 1px solid rgb(var(--v-theme-on-surface), 0.28); }
.rt tr.top td { border-top: 2px solid rgb(var(--v-theme-on-surface), 0.42); }
.rt tbody tr:hover td { background: rgb(var(--v-theme-on-surface), 0.035); }
.rt td.r, .rt td.v { font-family: var(--font-mono); }
.rt td.x { color: rgb(var(--v-theme-on-surface-variant)); }
.rt td.behind { color: rgb(var(--v-theme-warning)); }
.stats { font-size: var(--fs-micro); line-height: 1.35; color: rgb(var(--v-theme-on-surface-variant)); opacity: 0.8; }
.none { color: rgb(var(--v-theme-on-surface-variant)); opacity: 0.5; }
.best { font-weight: 700; }
.best .stats { font-weight: 400; }
.chip { margin-left: 6px; padding: 0 6px; border-radius: var(--radius-sm); font-size: var(--fs-micro); background: rgb(var(--v-theme-on-surface), 0.1); }
.more { margin-top: 8px; border: none; background: none; cursor: pointer; font: inherit; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); text-decoration: underline; text-underline-offset: 3px; }
.foot { margin-top: 10px; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
</style>
