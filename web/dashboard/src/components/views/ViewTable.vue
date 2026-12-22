<template>
  <!-- How to read the table, in one line: what the rows are grouped by, and
       what shows on the values. None of it is in the exports. -->
  <div class="vt-controls">
    <GroupBar v-if="rowKeys.length > 1" :layout="layout" :label="keyLabel" />
    <button v-if="layout.changed.value" type="button" class="vt-reset" @click="layout.reset()">{{ t('results.reset_layout') }}</button>
    <div class="vt-toggles">
      <button v-if="has.error" type="button" class="vt-toggle" :class="{ on: showError }" :aria-pressed="showError" :title="t('views.error_hint')" @click="showError = !showError">± {{ t('views.error') }}</button>
      <button v-if="has.best" type="button" class="vt-toggle" :class="{ on: showBest }" :aria-pressed="showBest" :title="comparedHint" @click="showBest = !showBest"><b>1</b><u>2</u> {{ t('views.best') }}</button>
      <button v-if="has.heat" type="button" class="vt-toggle" :class="{ on: showHeat }" :aria-pressed="showHeat" :title="comparedHint" @click="showHeat = !showHeat"><i class="vt-ramp" />{{ t('views.heat') }}</button>
      <PinHeadButton />
    </div>
  </div>
  <HeadTable class="vt-wrap">
    <table ref="table" class="vt" :class="{ 'vt-loose': !pinKeys, 'vt-sized': layout.widths.value }" :style="{ '--vt-head1': head1 + 'px', ...layout.tableStyle.value }">
      <colgroup v-if="layout.widths.value"><col v-for="c in columnIds" :key="c" :style="{ width: layout.widthOf(c) + 'px' }"></colgroup>
      <thead>
        <tr v-if="groups.length" class="vt-top">
          <th v-for="k in rowKeys" :key="k" rowspan="2" :colspan="keyParts[k]" class="vt-key vt-bottom vt-fix" :class="edge(k)" :style="stick(keyStart[k])">{{ keyLabel(k) }}<ColGrip @start="layout.startResize(`k:${k}:${keyParts[k] - 1}`, $event)" @auto="layout.autoWidths()" /></th>
          <th v-for="g in groups" :key="String(g.label)" :colspan="g.span" class="vt-group">{{ groupLabel(g.label) }}</th>
          <th v-if="rowMeta" rowspan="2" class="vt-src" :aria-label="t('views.source')" />
          <th v-if="hasState" rowspan="2" />
        </tr>
        <tr :class="groups.length ? 'vt-mid' : 'vt-top vt-mid'">
          <template v-if="!groups.length">
            <th v-for="k in rowKeys" :key="k" :colspan="keyParts[k]" class="vt-key vt-fix" :class="edge(k)" :style="stick(keyStart[k])">{{ keyLabel(k) }}<ColGrip @start="layout.startResize(`k:${k}:${keyParts[k] - 1}`, $event)" @auto="layout.autoWidths()" /></th>
          </template>
          <th v-for="(c, i) in result.columns" :key="i" class="vt-num" :aria-sort="ariaSort(i)">
            <button type="button" class="vt-sort" :class="{ on: sort?.col === i }" :title="t('views.sort_hint')" @click="cycleSort(i)">
              <v-icon v-if="sort?.col === i" size="14" class="vt-sort-icon">{{ sort.dir === 'desc' ? 'mdi-sort-descending' : 'mdi-sort-ascending' }}</v-icon>
              {{ columnLabel(c) }}<span v-if="c.better" class="vt-arrow">{{ c.better === 'higher' ? '↑' : '↓' }}</span>
            </button><ColGrip @start="layout.startResize(columnId(c, i), $event)" @auto="layout.autoWidths()" />
          </th>
          <th v-if="rowMeta && !groups.length" class="vt-src" :aria-label="t('views.source')" />
          <th v-if="hasState && !groups.length" />
        </tr>
      </thead>
      <tbody>
        <tr v-for="({ row, ri }, pos) in ordered" :key="ri" :class="[lead(pos), { 'vt-empty': row.empty, 'vt-last': pos === ordered.length - 1 }]">
          <template v-for="(k, ki) in rowKeys" :key="k">
            <td v-if="keyParts[k] === 1" class="vt-key vt-fix" :class="edge(k)" :style="stick(keyStart[k])">
              <template v-if="!repeated(pos, ki)">
                <span :title="whole(keyText(row, k), k)">{{ short(keyText(row, k), k) }}</span>
                <span v-if="k === 'metric' && rowBetter(row)" class="vt-arrow" :title="t('views.better_' + rowBetter(row))">{{ rowBetter(row) === 'higher' ? '↑' : '↓' }}</span>
              </template>
            </td>
            <!-- a value in parts ("A1 JA-plain | 准确率"): one sub-column
                 per part, so the bars line up down the table -->
            <template v-else>
              <td
                v-for="(p, pi) in keyCells(row, pos, ki, k)" :key="pi" class="vt-key vt-part vt-fix"
                :class="pi === keyParts[k] - 1 ? edge(k) : ''" :style="stick(keyStart[k] + pi)"
              >
                <span v-if="pi > 0 && p !== null" class="vt-bar" aria-hidden="true">|</span><span v-if="p" :title="whole(p, k, pi)">{{ short(p, k, pi) }}</span>
              </td>
            </template>
          </template>
          <template v-if="row.empty">
            <td :colspan="result.columns.length + (hasState ? 1 : 0) + (rowMeta ? 1 : 0)" class="vt-nodata">{{ t('views.no_data') }}</td>
          </template>
          <template v-else>
            <td
              v-for="(cell, ci) in row.cells" :key="ci" class="vt-num" :class="{ 'vt-hot': isHot(hot, ri, ci) }" :title="cellTitle(cell, nums[ci][ri]?.cut || (!showError && !!nums[ci][ri]?.err))" :style="showHeat ? heatStyle(marks[ri][ci]) : undefined"
              @mouseenter="hot = { row: ri, col: ci }" @mouseleave="hot = null"
            >
              <NumCell v-if="nums[ci][ri]" :num="nums[ci][ri]!" :main-class="rankClass(ri, ci)" :plain="!showError" />
              <span v-else :class="rankClass(ri, ci)">{{ cell.text }}</span>
              <span v-if="deltaWidth[ci]" class="vt-delta" :class="deltaClass(cell, result.columns[ci])" :style="{ minWidth: deltaWidth[ci] + 'ch' }">{{ deltaLabel(cell, result.columns[ci]) }}</span>
              <div v-if="!rowMeta && cellMeta(cell) && !cellMeta(cell)!.quiet" class="vt-meta" :title="cellMeta(cell)!.title">
                <StatusDot v-if="cellMeta(cell)!.dot" :status="cellMeta(cell)!.dot!" :size="10" /><span v-if="cellMeta(cell)!.mark">{{ cellMeta(cell)!.mark }}</span>
              </div>
            </td>
            <td v-if="rowMeta" class="vt-src" :title="rowMetaOf(row)?.title">
              <template v-if="rowMetaOf(row) && !rowMetaOf(row)!.quiet">
                <StatusDot v-if="rowMetaOf(row)!.dot" :status="rowMetaOf(row)!.dot!" :size="10" /><span v-if="rowMetaOf(row)!.mark">{{ rowMetaOf(row)!.mark }}</span>
              </template>
            </td>
            <td v-if="hasState" class="vt-state">{{ row.state ?? '' }}</td>
          </template>
        </tr>
      </tbody>
    </table>
  </HeadTable>
</template>

<script setup lang="ts">
import ColGrip from '@/components/ColGrip.vue'
import GroupBar from '@/components/GroupBar.vue'
import HeadTable from '@/components/HeadTable.vue'
import NumCell from '@/components/NumCell.vue'
import PinHeadButton from '@/components/PinHeadButton.vue'
import StatusDot from '@/components/StatusDot.vue'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ViewCell, ViewColumn, ViewResult, ViewRow } from '@/types/views'
import { cellNumber, formatKey, keyLabel as baseKeyLabel, keyPartCount, splitKey } from './viewFormat'
import { isHot, useViewHover } from './viewHover'
import { comparedKey, heatStyle, tableMarks } from './viewMarks'
import { usePreferences } from '@/composables/usePreferences'
import { alignNumbers } from '@/utils/numText'
import { useTableLayout } from '@/composables/useTableLayout'
import { fitMiddle, middleEllipsis } from '@/utils/middleEllipsis'
import { regroup } from '@/utils/regroup'

const props = defineProps<{ result: ViewResult; /** what its layout is remembered under */ layoutId?: string }>()
const { t } = useI18n()
const hot = useViewHover()

// A key with the same value in every row (e.g. fixed by a filter) says
// nothing a paper table would print; it stays in the exports. The metric
// of a metric_rows table always shows: it is what the row is.
const ownKeys = computed(() => {
  const keys = props.result.row_keys ?? []
  const rows = props.result.rows
  if (rows.length < 2) return keys
  const varying = keys.filter((k) => k === 'metric' || rows.some((r) => r.key[k] !== rows[0].key[k]))
  return varying.length ? varying : keys
})
const table = ref<HTMLTableElement>()
const layout = useTableLayout({ id: () => props.layoutId || props.result.name, table, columns: () => columnIds.value, keys: () => ownKeys.value })
/** Grouped by the reader's order of the keys, else the view's. */
const rowKeys = computed(() => layout.order.value)
const columnId = (c: ViewColumn, i: number) => `v:${[c.group, c.name || i].filter((x) => x !== undefined && x !== null).join('/')}`
const columnIds = computed(() => [
  ...rowKeys.value.flatMap((k) => Array.from({ length: keyParts.value[k] }, (_, i) => `k:${k}:${i}`)),
  ...props.result.columns.map(columnId), ...(rowMeta.value ? ['source'] : []), ...(hasState.value ? ['state'] : []),
])

const keyText = (row: ViewRow, k: string) => formatKey(row.key[k], props.result.key_formats?.[k])
// A text key is as wide as it needs up to KEY_MAX characters; a longer one
// (a path, a long name) is cut in the middle — its ends tell values apart —
// with the whole value on hover. The numbers must stay on screen.
const KEY_MAX = 32
/** A column the reader sized shows what fits it. */
const font = ref('')
const short = (text: string, k: string, part = 0) => {
  const w = layout.widthOf(`k:${k}:${part}`)
  return w === null ? middleEllipsis(text, KEY_MAX) : fitMiddle(text, w - 30, font.value)
}
const whole = (text: string, k: string, part = 0) => (short(text, k, part) === text ? undefined : text)
const keyParts = computed<Record<string, number>>(() => Object.fromEntries(rowKeys.value.map((k) =>
  [k, keyPartCount(props.result.rows.map((r) => keyText(r, k)))])))
/** The parts of a row key, padded to its sub-columns; null where the
 *  value repeats the row above (printed once). */
function keyCells(row: ViewRow, pos: number, ki: number, k: string): (string | null)[] {
  if (repeated(pos, ki)) return Array.from({ length: keyParts.value[k] }, () => null)
  const ps = splitKey(keyText(row, k))
  return Array.from({ length: keyParts.value[k] }, (_, i) => ps[i] ?? '')
}

// The header and the row keys stay in view while the values scroll under
// them: the key sub-columns stick at their measured left offsets.
const keyStart = computed<Record<string, number>>(() => {
  let at = 0
  return Object.fromEntries(rowKeys.value.map((k) => { const s = at; at += keyParts.value[k]; return [k, s] }))
})
const keyCols = computed(() => rowKeys.value.reduce((n, k) => n + keyParts.value[k], 0))
// They stick only while they leave room for the values: keys wider than
// PIN_SHARE of the visible width scroll away with the rest, so no value is
// ever hidden behind them for good.
const PIN_SHARE = 0.6
const lefts = ref<number[]>([])
const head1 = ref(0)
const pinKeys = ref(true)
function measure() {
  const el = table.value
  if (!el) return
  const all = [...el.querySelectorAll<HTMLElement>('tbody tr:first-child > td')]
  const tds = all.slice(0, keyCols.value)
  if (tds[0]) {
    const c = getComputedStyle(tds[0]) // c.font is '' when a part of it (tabular digits) has no shorthand
    font.value = `${c.fontWeight} ${c.fontSize} ${c.fontFamily}`
  }
  // summed widths, not offsetLeft: a stuck cell reports where it is stuck
  let keysWidth = 0
  lefts.value = tds.map((td) => { const x = keysWidth; keysWidth += td.offsetWidth; return x })
  const room = el.parentElement?.clientWidth ?? 0
  pinKeys.value = !room || keysWidth <= room * PIN_SHARE
  head1.value = groups.value.length ? (el.querySelector<HTMLElement>('thead tr:first-child > th.vt-group')?.offsetHeight ?? 0) : 0
}
const stick = (col: number) => ({ left: `${lefts.value[col] ?? 0}px` })
const edge = (k: string) => (keyStart.value[k] + keyParts.value[k] === keyCols.value ? 'vt-edge' : '')
let ro: ResizeObserver | undefined
onMounted(() => {
  measure()
  if (typeof ResizeObserver !== 'undefined' && table.value) {
    ro = new ResizeObserver(measure)
    ro.observe(table.value)
  }
})
onBeforeUnmount(() => ro?.disconnect())
watch([() => props.result, rowKeys, layout.widths], () => nextTick(measure))

function keyLabel(k: string): string {
  return k === 'metric' && props.result.row_keys[0] === 'metric' ? t('views.metric') : baseKeyLabel(k)
}

/** metric_rows columns are "<axis>=<at>"; under the axis header the value
 *  alone reads better. */
function columnLabel(c: ViewColumn): string {
  return c.at !== undefined && byAxis.value ? formatKey(c.at) : c.name
}
const byAxis = computed(() => props.result.row_keys[0] === 'metric' && !!props.result.pivot_axis)

/** The direction an estimate row declares (runq.stats better=). */
function rowBetter(row: ViewRow): string {
  return row.cells.find((c) => c.better)?.better ?? ''
}
const hasState = computed(() => props.result.rows.some((r) => r.state))

/** Consecutive pivot groups → one spanning header cell each; a metric_rows
 *  table gets its axis name over all its columns. */
const groups = computed(() => {
  if (byAxis.value) return [{ label: props.result.pivot_axis, span: props.result.columns.length }]
  const out: { label: unknown; span: number }[] = []
  for (const c of props.result.columns) {
    if (c.group === undefined || c.group === null) return []
    const last = out[out.length - 1]
    if (last && last.label === c.group) last.span++
    else out.push({ label: c.group, span: 1 })
  }
  return out
})

// A pivot value alone ("1", "2") does not say what it is: name the axis
// ("k = 1"). The metric_rows header is already the axis name.
function groupLabel(label: unknown): string {
  const axis = props.result.pivot_axis
  return axis && !byAxis.value ? `${baseKeyLabel(axis)} = ${formatKey(label)}` : String(label)
}

// Click a value column's header: high → low, low → high, then the view's
// own order. Rows without a value there go last either way.
const sort = ref<{ col: number; dir: 'desc' | 'asc' } | null>(null)
function cycleSort(col: number) {
  const s = sort.value
  sort.value = s?.col !== col ? { col, dir: 'desc' } : s.dir === 'desc' ? { col, dir: 'asc' } : null
}
function ariaSort(col: number): 'descending' | 'ascending' | undefined {
  return sort.value?.col === col ? (sort.value.dir === 'desc' ? 'descending' : 'ascending') : undefined
}
const ordered = computed(() => {
  const own = props.result.rows.map((row, ri) => ({ row, ri }))
  const rows = layout.reordered.value ? regroup(own, rowKeys.value, ({ row }, k) => row.key[k]) : own
  const s = sort.value
  if (!s) return rows
  const val = (r: ViewRow) => (r.empty ? null : cellNumber(r.cells[s.col]))
  return rows.sort((a, b) => {
    const va = val(a.row), vb = val(b.row)
    if (va === null || vb === null) return va === vb ? a.ri - b.ri : va === null ? 1 : -1
    return (s.dir === 'desc' ? vb - va : va - vb) || a.ri - b.ri
  })
})

/** Outer row keys repeat down a block; print them once (like \multirow).
 *  A sorted table breaks the blocks, so every row prints its keys. */
function repeated(pos: number, ki: number): boolean {
  if (sort.value || pos === 0 || ki >= rowKeys.value.length - 1) return false
  const prev = ordered.value[pos - 1].row.key
  const cur = ordered.value[pos].row.key
  return rowKeys.value.slice(0, ki + 1).every((k) => prev[k] === cur[k])
}

/** A row that opens a group: a heavier line above it, heavier still where
 *  the outermost key changes. */
function lead(pos: number): string {
  const n = rowKeys.value.length
  if (sort.value || pos === 0 || n < 2 || repeated(pos, n - 2)) return ''
  if (n > 2 && !repeated(pos, 0)) return 'vt-lead vt-lead-top'
  // between two groups of one row each there is nothing to set apart
  const starts = (at: number) => at >= ordered.value.length || !repeated(at, n - 2)
  return starts(pos - 1) && starts(pos + 1) ? '' : 'vt-lead'
}

// Values lined up per column (and metric); long digits are cut here and whole on hover
// and in the exports.
const nums = computed(() => props.result.columns.map((c, ci) =>
  alignNumbers(props.result.rows.map((r) => (r.empty ? '' : r.cells[ci]?.text ?? '')), !!c.format, props.result.rows.map((r) => r.key.metric))))

// ── What shows on the values ──
const { showError, showBest, showHeat } = usePreferences()
const marks = computed(() => tableMarks(props.result.rows, props.result.columns, rowKeys.value))
const has = computed(() => ({
  error: nums.value.some((col) => col.some((n) => n?.err)),
  best: marks.value.some((r) => r.some((m) => m?.rank)),
  heat: marks.value.some((r) => r.some((m) => m)),
}))
const comparedHint = computed(() => {
  const k = comparedKey(rowKeys.value)
  return k ? t(rowKeys.value.length > 1 ? 'views.compared_within' : 'views.compared', { key: keyLabel(k) }) : undefined
})
/** Best in bold, second underlined, among the rows a reader compares. */
function rankClass(ri: number, ci: number): string {
  const rank = showBest.value ? marks.value[ri][ci]?.rank : 0
  return rank === 1 ? 'vt-bold' : rank === 2 ? 'vt-under' : ''
}

/** Δ is better or worse by the column's direction; undeclared stays neutral.
 *  Colour plus ▲/▼, never the status green/red (U3: red means a failure). */
function deltaVerdict(cell: ViewCell, col?: ViewColumn): 'better' | 'worse' | '' {
  if (!col?.better || !cell.delta) return ''
  return (col.better === 'higher' ? cell.delta > 0 : cell.delta < 0) ? 'better' : 'worse'
}
function deltaClass(cell: ViewCell, col?: ViewColumn): string {
  const v = deltaVerdict(cell, col)
  return v ? `delta-${v}` : ''
}
function deltaMark(cell: ViewCell, col?: ViewColumn): string {
  const v = deltaVerdict(cell, col)
  return v === 'better' ? '▲ ' : v === 'worse' ? '▼ ' : ''
}

const deltaLabel = (cell: ViewCell, col?: ViewColumn) => (cell.delta_text ? `(${deltaMark(cell, col)}${cell.delta_text})` : '')
// The base row has no Δ: it keeps the room, or its value would sit off-centre.
const deltaWidth = computed(() => props.result.columns.map((c, ci) =>
  Math.max(0, ...props.result.rows.map((r) => (r.empty || !r.cells[ci] ? 0 : deltaLabel(r.cells[ci], c).length)))))

// Where a value came from, said only when it is not the usual case: the
// status as its grammar shape (■ killed, ✕ failed, ? unknown…) and a
// pinned version as "v2"; a succeeded latest value stays blank. Hover
// gives the full "status: …; version: …". Aggregates over versions that
// differ say "mixed".
interface Meta { title: string; quiet: boolean; dot?: string; mark: string }
function cellMeta(cell: ViewCell): Meta | null {
  const cs = (cell.contributors ?? []).filter((c) => c.status)
  if (!cs.length) return null
  const statuses = new Set(cs.map((c) => c.status))
  const versions = new Set(cs.map((c) => (c.pinned ? String(c.version) : 'latest')))
  const status = statuses.size === 1 ? cs[0].status! : 'mixed'
  const version = versions.size === 1 ? [...versions][0] : 'mixed'
  const mark = [status === 'mixed' ? 'mixed' : '', version === 'latest' ? '' : version === 'mixed' ? 'v mixed' : `v${version}`]
    .filter(Boolean).join(' ')
  return {
    title: `status: ${status}; version: ${version}`,
    quiet: status === 'success' && version === 'latest',
    dot: status === 'success' || status === 'mixed' ? undefined : status,
    mark,
  }
}

// When every value of a row comes from the same version (the usual case),
// its source shows once, in its own column; otherwise under each value.
function rowMetaOf(row: ViewRow): Meta | null {
  const metas = row.cells.map(cellMeta).filter((m): m is Meta => !!m)
  const first = metas[0]
  if (!first || metas.some((m) => m.title !== first.title)) return null
  return first
}
const rowMeta = computed(() => {
  const rows = props.result.rows.filter((r) => !r.empty)
  // only worth a column when some row is not the usual succeeded-latest
  return rows.some((r) => r.cells.some((c) => cellMeta(c) && !cellMeta(c)!.quiet))
    && rows.every((r) => !r.cells.some((c) => cellMeta(c)) || rowMetaOf(r))
})

function cellTitle(cell: ViewCell, cut = false): string {
  const parts: string[] = []
  if (cell.exact || cut) parts.push(cell.exact ?? cell.text)
  if (cell.n !== undefined) parts.push(`n = ${cell.n}`)
  if (cell.contributors?.length) parts.push(cell.contributors.map((c) => c.source_id).join(', '))
  return parts.join('\n')
}
</script>

<style scoped>
/* The dashboard's own table: the paper look (serif, three rules) belongs to
   the exports (LaTeX, Markdown, figures), not the screen. */
/* The header (top, HeadTable) and the row keys (left) can stay in view;
   separate borders so they travel with the cells. The keys take what they
   need, the values share the rest. */
.vt-controls { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 16px; min-height: 34px; margin-bottom: 6px; }
.vt-reset { border: none; background: none; padding: 0; cursor: pointer; font: inherit; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); text-decoration: underline; text-underline-offset: 3px; }
.vt-toggles { display: flex; align-items: center; gap: 4px; margin-left: auto; }
.vt-toggle {
  display: inline-flex; align-items: center; gap: 5px; height: 26px; padding: 0 9px; border: 1px solid transparent; border-radius: var(--radius); background: none; cursor: pointer;
  font: inherit; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant));
}
.vt-toggle:hover { color: rgb(var(--v-theme-on-surface)); }
.vt-toggle.on { background: rgb(var(--v-theme-on-surface), 0.07); color: rgb(var(--v-theme-on-surface)); }
.vt-toggle b + u { margin-left: -2px; }
.vt-ramp { width: 16px; height: 10px; border-radius: 2px; background: linear-gradient(90deg, var(--delta-worse), transparent, var(--delta-better)); }
.vt-wrap { --vt-bg: rgb(var(--v-theme-surface)); }
.vt { border-collapse: separate; border-spacing: 0; width: 100%; background: var(--vt-bg); font-size: var(--fs-base); font-variant-numeric: tabular-nums; }
.vt th, .vt td { padding: 5px 14px; white-space: nowrap; }
.vt th {
  padding-block: 4px; font-weight: 500; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant));
  border-bottom: 0.5px solid rgb(var(--v-theme-outline-variant));
  background: var(--vt-bg);
}
.vt thead tr.vt-mid:not(.vt-top) th { top: calc(var(--head-top) + var(--vt-head1)); }
.vt .vt-fix { position: sticky; z-index: 1; background: var(--vt-bg); }
.vt th.vt-fix { z-index: 3; }
.vt.vt-loose td.vt-fix { position: static; }
.vt.vt-loose th.vt-fix { left: auto !important; z-index: 2; }
.vt.vt-loose .vt-edge { box-shadow: none; }
.vt .vt-edge { box-shadow: inset -1px 0 0 rgb(var(--v-theme-outline-variant)); }
.vt tbody tr:hover td.vt-fix { background: linear-gradient(rgb(var(--v-theme-on-surface), 0.035), rgb(var(--v-theme-on-surface), 0.035)), var(--vt-bg); }
.vt td { border-bottom: 0.5px solid rgb(var(--v-theme-outline-variant), 0.5); }
.vt tr.vt-lead td { border-top: 1px solid rgb(var(--v-theme-on-surface), 0.28); }
.vt tr.vt-lead-top td { border-top: 2px solid rgb(var(--v-theme-on-surface), 0.42); }
.vt tbody tr:hover td { background: rgb(var(--v-theme-on-surface), 0.035); }
.vt tbody td.vt-hot { background: rgb(var(--v-theme-primary), 0.12); box-shadow: inset 0 0 0 1px rgb(var(--v-theme-primary), 0.5); }
.vt-key { width: 1%; text-align: left; }
.vt th { position: relative; }
.vt-sized th, .vt-sized td { overflow: hidden; text-overflow: ellipsis; }
.vt td.vt-part { padding-right: 0; }
.vt td.vt-part + td.vt-part { padding-left: 10px; }
.vt td.vt-part:last-of-type, .vt td.vt-part:has(+ td:not(.vt-part)) { padding-right: 12px; }
.vt-bar { margin-right: 10px; color: rgb(var(--v-theme-on-surface-variant)); opacity: 0.6; }
.vt td.vt-key { color: rgb(var(--v-theme-on-surface)); }
.vt-num { text-align: center; }
.vt-sort {
  display: inline-flex; align-items: center; gap: 2px; border: none; background: none; padding: 0; cursor: pointer;
  font: inherit; color: inherit;
}
.vt-sort:hover, .vt-sort.on { color: rgb(var(--v-theme-on-surface)); }
.vt-sort-icon { color: rgb(var(--v-theme-primary)); }
.vt td.vt-num { font-family: var(--font-mono); font-size: var(--fs-meta); }
.vt-group { text-align: center; }
.vt-meta { font-family: var(--font-mono); font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); line-height: 1.3; }
.vt-src { width: 1%; white-space: nowrap; text-align: left; font-family: var(--font-mono); font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.vt-src > *, .vt-meta > * { vertical-align: middle; }
.vt-src span, .vt-meta span { margin-left: 4px; }
.vt-meta { font-family: var(--font-mono); font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.vt-arrow { margin-left: 2px; color: rgb(var(--v-theme-on-surface-variant)); }
.vt :deep(.vt-bold) { font-weight: 700; }
.vt :deep(.vt-under) { text-decoration: underline; text-underline-offset: 3px; }
.vt-delta { display: inline-block; text-align: left; font-size: var(--fs-micro); margin-left: 4px; color: rgb(var(--v-theme-on-surface-variant)); }
.vt-state { font-family: var(--font-mono); font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.vt-empty td { color: rgb(var(--v-theme-on-surface-variant)); }
.vt-nodata { font-size: var(--fs-meta); }
</style>
