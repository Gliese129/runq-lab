<template>
  <!-- The experiment's cells, laid out for watching them run: the name,
       then at once how its shown version is doing (state, step, time),
       then the picked metrics and the version. What a cell changes comes
       last: a column per param while there are few, else one short
       "differs from the baseline in" summary. Scheduler params are not
       here — they say how a cell was queued, not what it is; the full
       plan table is folded under this one. The open cell's details unfold
       right under its row (the #expand slot), one cell at a time. -->
  <div ref="root" class="cells">
    <div class="cells-scroll">
      <table class="cells-table">
        <thead>
          <tr>
            <th v-if="selected" class="pick">
              <input
                type="checkbox" :aria-label="t('cells.select_all')"
                :checked="selected.length > 0 && selected.every(Boolean)"
                :indeterminate.prop="selected.some(Boolean) && !selected.every(Boolean)"
                @change="emit('toggleAll', ($event.target as HTMLInputElement).checked)"
              >
            </th>
            <th class="run">{{ t('plan.run') }}</th>
            <th class="status-col">{{ t('plan.status') }}</th>
            <th v-for="m in metrics" :key="m" class="metric-col mono" :title="m">{{ shortMetric(m) }}</th>
            <th v-if="multiVersion" class="ver-col">{{ t('cells.version') }}</th>
            <template v-if="paramColumns">
              <th v-for="(c, j) in plan.columns" :key="c" class="mono">
                {{ c }}<span v-if="prefixes[j]" class="prefix" :title="prefixes[j]">{{ t('plan.prefix_under', { p: middleEllipsis(prefixes[j], 28) }) }}</span>
              </th>
            </template>
            <th v-else-if="plan.columns.length" class="diff-col">{{ t('cells.vs_baseline') }}</th>
          </tr>
        </thead>
        <tbody>
          <template v-for="(r, i) in rows" :key="r.name">
          <tr
            class="link" :class="{ base: r.baseline, dim: !!dim?.[i], current: current === i, 'flash-fail': !!flash?.[i] }"
            :data-row="i"
            :aria-current="current === i ? 'true' : undefined"
            :aria-expanded="$slots.expand ? current === i : undefined"
            @click="emit('open', i)"
          >
            <td v-if="selected" class="pick" @click.stop>
              <input type="checkbox" :aria-label="t('cells.select', { cell: r.name })" :checked="!!selected[i]" @change="emit('toggle', i)">
            </td>
            <td class="run">
              <span>{{ r.name }}</span>
              <span v-if="r.baseline" class="tag">{{ t('plan.baseline') }}</span>
              <span v-if="tags?.[i]" class="tag" :class="{ accent: accent?.[i] }">{{ tags[i] }}</span>
            </td>
            <td class="status-col">
              <div class="status-cell">
                <StatusDot :status="r.status" kind="task" :size="8" />
                <span :style="{ color: r.css }">{{ t('status.task.' + r.status) }}</span>
                <span v-if="r.step != null" class="detail">· {{ t('cells.step', { n: r.step }) }}</span>
                <span v-if="r.duration" class="detail">· {{ r.duration }}</span>
              </div>
              <div v-if="r.note" class="status-note">{{ r.note }}</div>
            </td>
            <td v-for="(m, k) in metrics" :key="m" class="metric-col">
              <span v-if="r.values[k] != null" class="metric" :title="String(r.values[k])">
                <span class="mbar" :style="{ width: `${barWidth(k, r.values[k]!)}px` }" />
                <span class="mono">{{ fmt(r.values[k]!) }}</span>
                <span v-if="delta(k, i)" class="delta mono">{{ delta(k, i) }}</span>
              </span>
            </td>
            <td v-if="multiVersion" class="ver-col">
              <span v-if="r.versions > 1" class="ver" :title="versionTitle?.(cells[i])">
                v{{ r.version }}/{{ r.versions }}
                <v-icon v-if="r.pinned" size="13" :title="t('cells.pinned')">mdi-pin-outline</v-icon>
              </span>
            </td>
            <template v-if="paramColumns">
              <td v-for="(c, j) in r.params" :key="j" class="mono param" :class="{ missing: c.missing }" :title="c.same ? undefined : c.text">
                {{ c.same ? '' : middleEllipsis(prefixes[j] && !c.missing ? c.text.slice(prefixes[j].length) : c.text, 30) }}
              </td>
            </template>
            <td v-else-if="plan.columns.length" class="diff-col mono" :title="r.diffTitle">{{ r.diffText }}</td>
          </tr>
          <tr v-if="current === i && $slots.expand" class="expand-row">
            <td :colspan="colCount"><div class="expand-body"><slot name="expand" :index="i" /></div></td>
          </tr>
          </template>
        </tbody>
      </table>
    </div>
    <div v-if="hint" class="hint">{{ hint }}</div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { PlanModel, TaskView } from '@/types/api'
import { earlierOutcome, type CellView } from '@/utils/jobCells'
import { diffFromBaseline, distinctPart, namedByCell, sharedPrefixes } from '@/utils/planColumns'
import { middleEllipsis } from '@/utils/middleEllipsis'
import { formatDuration } from '@/utils/relativeTime'
import { statusStyle } from './statusGrammar'
import StatusDot from './StatusDot.vue'

/** Past this many varying params the param columns give way to the summary. */
const MAX_PARAM_COLUMNS = 4
/** How many differences the summary spells out before "+N". */
const SUMMARY_ITEMS = 3

const props = defineProps<{
  /** the plan as the backend lays it out (param columns, baseline) */
  plan: PlanModel
  /** the experiment's cells; a row each, in this order */
  cells: CellView[]
  /** the status to show for a version (overlays the local cancelling state) */
  statusOf: (v: TaskView) => string
  /** logged metrics to show beside the status, a column each */
  metrics: string[]
  /** per-row checkbox state; absent = the table offers no selection */
  selected?: boolean[]
  /** the row whose details are open (under it, with an #expand slot) */
  current?: number
  /** per-row label after the name (what a focused submission did) */
  tags?: Array<string | undefined>
  /** per-row: the label is the row's news */
  accent?: boolean[]
  /** per-row: shown faded (a focused submission did not touch it) */
  dim?: boolean[]
  /** per-row: just failed (flashes once) */
  flash?: boolean[]
  /** hover text of a cell's version (its submission and note) */
  versionTitle?: (c: CellView) => string
  /** one quiet line under the table saying what a row offers */
  hint?: string
}>()
const emit = defineEmits<{ open: [index: number]; toggle: [index: number]; toggleAll: [on: boolean] }>()
const { t } = useI18n()

const prefixes = computed(() => sharedPrefixes(props.plan))
const paramColumns = computed(() => props.plan.columns.length > 0 && props.plan.columns.length <= MAX_PARAM_COLUMNS)
const multiVersion = computed(() => props.cells.some((c) => c.versions.length > 1))
const colCount = computed(() => (props.selected ? 1 : 0) + 2 + props.metrics.length + (multiVersion.value ? 1 : 0)
  + (paramColumns.value ? props.plan.columns.length : props.plan.columns.length ? 1 : 0))

// The open row stays in view (a deep link, or ↑↓ past the window's edge).
const root = ref<HTMLElement | null>(null)
watch(() => props.current, (i) => {
  if (i == null || i < 0) return
  nextTick(() => root.value?.querySelector(`tr[data-row="${i}"]`)?.scrollIntoView({ block: 'nearest' }))
}, { immediate: true })

// A path under the directory its column shares is said by what differs.
function tail(param: string, text: string): string {
  const p = prefixes.value[props.plan.columns.indexOf(param)]
  return p && text.startsWith(p) ? `…/${text.slice(p.length)}` : text
}

// The baseline row's value of a param ('' without a baseline).
function baseText(param: string): string {
  return props.plan.rows[props.plan.baseline_index]?.cells[props.plan.columns.indexOf(param)]?.text ?? ''
}

// Latest wins: when the shown version failed or was killed, one small line
// says what an earlier version did ("v1 succeeded").
function noteOf(c: CellView): string {
  const e = earlierOutcome(c)
  if (!e) return ''
  if (e.status === 'success') return t('cells.earlier_success', { n: e.version })
  return e.step != null ? t('cells.earlier_failed_at', { n: e.version, step: e.step }) : t('cells.earlier_failed', { n: e.version })
}

const rows = computed(() => props.cells.map((c) => {
  const v = c.selected
  const status = props.statusOf(v)
  const at = props.plan.rows.findIndex((r) => r.run === c.name)
  const secs = status === 'pending' ? v.queue_seconds : v.elapsed_seconds
  const diff = at >= 0 ? diffFromBaseline(props.plan, at) : []
  // The summary leaves out what the cell's name already says, and shows
  // the part of a value that differs from the baseline's (full on hover).
  const told = diff.filter(([, val]) => !namedByCell(c.name, val))
  const said = told.slice(0, SUMMARY_ITEMS).map(([k, val]) => `${k}=${middleEllipsis(distinctPart(tail(k, val), tail(k, baseText(k))), 22)}`)
  if (told.length > SUMMARY_ITEMS) said.push(`+${told.length - SUMMARY_ITEMS}`)
  return {
    name: c.name,
    baseline: at >= 0 && at === props.plan.baseline_index,
    status,
    css: statusStyle('task', status).css,
    step: v.current_step,
    duration: secs != null && secs > 0 ? formatDuration(secs) : '',
    note: noteOf(c),
    values: props.metrics.map((k) => v.metrics?.[k]),
    versions: c.versions.length,
    version: v.version ?? c.versions.length,
    pinned: c.pinned,
    params: at >= 0 ? props.plan.rows[at].cells : [],
    diffText: said.join(' · '),
    diffTitle: diff.map(([k, val]) => `${k} = ${val}`).join('\n') || undefined,
  }
}))

// Metric columns: a bar per row (relative to the column's largest
// magnitude), the value to 5 significant digits (full on hover), the
// difference from the baseline row. Which way is better is not known here,
// so Δ stays neutral.
const maxima = computed(() => props.metrics.map((_, k) => Math.max(0, ...rows.value.map((r) => Math.abs(r.values[k] ?? 0)))))
const barWidth = (k: number, v: number) => (maxima.value[k] ? Math.round((Math.abs(v) / maxima.value[k]) * 40) : 0)
const fmt = (v: number) => String(Number(v.toPrecision(5)))
function delta(k: number, i: number): string {
  const b = rows.value.findIndex((r) => r.baseline)
  const mine = rows.value[i].values[k]
  const base = rows.value[b]?.values[k]
  if (i === b || mine == null || base == null) return ''
  const d = mine - base
  return d === 0 ? '±0' : `${d > 0 ? '+' : '−'}${fmt(Math.abs(d))}`
}
const shortMetric = (name: string) => (name.length > 24 ? `…${name.slice(-23)}` : name)
</script>

<style scoped>
.cells-scroll { overflow-x: auto; }
.cells-table { border-collapse: collapse; font-size: var(--fs-base); width: 100%; }
.cells-table th {
  text-align: left; font-weight: 500; font-size: var(--fs-meta); white-space: nowrap;
  color: rgb(var(--v-theme-on-surface-variant));
  padding: 6px 10px; border-bottom: 0.5px solid rgb(var(--v-theme-outline-variant));
}
.cells-table td { height: var(--row-h); padding: 0 10px; border-bottom: 0.5px solid rgb(var(--v-theme-outline-variant), 0.5); white-space: nowrap; }
.cells-table tr.base td { background: rgb(var(--v-theme-on-surface), 0.035); }
.cells-table tr.link { cursor: pointer; }
.cells-table tr.link:hover td { background: rgb(var(--v-theme-on-surface), 0.05); }
.cells-table tr.current td { background: rgb(var(--v-theme-on-surface), 0.08); }
.cells-table tr.dim td { color: rgb(var(--v-theme-on-surface-variant)); }
.pick { width: 1%; padding-right: 0 !important; }
.pick input { cursor: pointer; accent-color: rgb(var(--v-theme-primary)); }
.mono { font-family: var(--font-mono); font-size: var(--fs-meta); }
.run { font-weight: 500; width: 1%; }
.tag {
  margin-left: 6px; font-size: var(--fs-micro); font-weight: 400; padding: 0 6px; border-radius: 999px;
  color: rgb(var(--v-theme-on-surface-variant)); border: 0.5px solid rgb(var(--v-theme-outline-variant));
}
.tag.accent { color: rgb(var(--v-theme-primary)); border-color: rgb(var(--v-theme-primary), 0.5); }
.status-col { width: 1%; }
.status-cell { display: flex; align-items: center; gap: 6px; font-size: var(--fs-meta); }
.detail { color: rgb(var(--v-theme-on-surface-variant)); font-variant-numeric: tabular-nums; }
.status-note { padding: 0 0 5px 14px; margin-top: -3px; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.metric-col { width: 1%; }
.metric { display: inline-flex; align-items: center; gap: 6px; }
.mbar { display: inline-block; height: 6px; border-radius: 3px; background: rgb(var(--v-theme-primary), 0.55); }
.delta { color: rgb(var(--v-theme-on-surface-variant)); }
.ver-col { width: 1%; }
.ver { display: inline-flex; align-items: center; gap: 3px; font-family: var(--font-mono); font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.prefix { display: block; font-weight: 400; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.param.missing { color: rgb(var(--v-theme-on-surface-variant)); }
/* the summary takes what width is left and cuts itself short (full list on hover) */
td.diff-col { max-width: 0; width: 100%; overflow: hidden; text-overflow: ellipsis; color: rgb(var(--v-theme-on-surface-variant)); }
.cells-table tr.expand-row > td { height: auto; padding: 0; white-space: normal; cursor: default; background: rgb(var(--v-theme-on-surface), 0.025); }
.expand-body { padding: 10px 14px 12px; animation: expand-in var(--dur-base, 180ms) ease-out; }
@keyframes expand-in { from { opacity: 0; transform: translateY(-4px); } }
@media (prefers-reduced-motion: reduce) { .expand-body { animation: none; } }
.hint { margin-top: 6px; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
</style>
