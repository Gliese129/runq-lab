<template>
  <!-- A step's cells as a small table: each place is a cell, in its state's
       colour, and picks its run. Cells of the picked one's scheduler job are
       outlined; a cell in shards shows them as a cut band. -->
  <div class="grid-box">
    <table class="cell-grid">
      <thead v-if="grid.rowName">
        <tr>
          <th class="corner" scope="col">{{ grid.rowName }}</th>
          <th v-for="c in grid.cols" :key="c.full" scope="col" :title="`${grid.colName} ${c.full}`.trim()">{{ middleEllipsis(c.label, 20) }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(r, i) in grid.rows" :key="r.full">
          <th scope="row" :title="grid.rowName ? `${grid.rowName} ${r.full}` : undefined">{{ middleEllipsis(r.label, 34) }}</th>
          <td v-for="(c, j) in grid.at[i]" :key="j">
            <button
              v-if="c" type="button" class="place" :class="[worst(c), { on: has(c, selected), mate: mates.has(c.key), 'flash-fail': c.runs.some((x) => failing.has(x.id)) }]"
              :style="{ '--tone': statusStyle('task', worst(c)).css }" :aria-pressed="has(c, selected)" :aria-label="about(c, i, j)" :title="about(c, i, j)"
              @click="pick(c)"
            >
              <span>{{ text(c) }}</span>
              <span v-if="c.runs.length > 1" class="bands"><span v-for="x in c.runs" :key="x.id" :style="blockStyle('task', displayStatus(x))" /></span>
            </button>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { blockStyle, STATUS_GLYPH, statusStyle } from '@/components/statusGrammar'
import { useCancelling } from '@/composables/useCancelling'
import { valueText } from '@/utils/ablation'
import type { CellGrid } from '@/utils/cellGrid'
import type { CellRuns } from '@/utils/cellRuns'
import { lookFirst, runSeconds } from '@/utils/flowGraph'
import { middleEllipsis } from '@/utils/middleEllipsis'
import { shortDuration } from '@/utils/relativeTime'

const props = defineProps<{ grid: CellGrid; selected: string; failing: Set<string>; now: number }>()
const emit = defineEmits<{ select: [id: string] }>()
const { t } = useI18n()
const { displayStatus } = useCancelling()

const has = (c: CellRuns, id: string) => c.runs.some((r) => r.id === id)
const worst = (c: CellRuns) => displayStatus(lookFirst(c.runs)[0])
/** the longest of its runs: how long the cell took */
function time(c: CellRuns): string {
  const secs = c.runs.map((r) => runSeconds(r, props.now)).filter((s): s is number => s != null)
  return secs.length ? shortDuration(Math.max(...secs)) : ''
}
function text(c: CellRuns): string {
  const s = worst(c), took = time(c)
  return s === 'success' && took ? took : [STATUS_GLYPH[s] ?? '?', s === 'pending' ? '' : took].filter(Boolean).join(' ')
}
function about(c: CellRuns, i: number, j: number): string {
  const r = lookFirst(c.runs)[0]
  const word = t(r.status === 'pending' && r.waiting ? 'status.task.waiting' : 'status.task.' + worst(c))
  const head = [c.cell && props.grid.rows[i].label !== `#${c.cell}` ? `#${c.cell}` : '', props.grid.rows[i].label, props.grid.cols[j].label, [word, time(c)].filter(Boolean).join(' ')].filter(Boolean).join(' · ')
  const rest = props.grid.rest.map((p) => [p.name, valueText(r.params?.[p.name])]).filter(([, v]) => v).map(([k, v]) => `${k} ${v}`)
  return [head, ...rest].join('\n')
}
function pick(c: CellRuns) { if (!has(c, props.selected)) emit('select', lookFirst(c.runs)[0].id) }

// The other cells in the picked one's scheduler job.
const mates = computed(() => {
  const all = props.grid.at.flat().filter((c): c is CellRuns => !!c)
  const jobs = new Set(all.filter((c) => has(c, props.selected)).flatMap((c) => c.runs.map((r) => r.sched_job)).filter(Boolean))
  return new Set(all.filter((c) => c.runs.some((r) => jobs.has(r.sched_job))).map((c) => c.key))
})
</script>

<style scoped>
.grid-box { max-width: 100%; max-height: 420px; overflow: auto; padding: 3px; margin: -3px; }
.cell-grid { border-collapse: separate; border-spacing: 3px; font-size: var(--fs-meta); }
th { font-weight: 400; color: rgb(var(--v-theme-on-surface-variant)); white-space: nowrap; }
thead th { padding: 0 6px 2px; text-align: center; font-size: var(--fs-micro); }
thead .corner { padding-left: 0; text-align: left; }
tbody th { padding-right: 10px; text-align: left; }
td { padding: 0; }
.place {
  position: relative; display: flex; align-items: center; justify-content: center; width: 100%; min-width: 68px; height: 28px; padding: 0 8px; overflow: hidden;
  border: 1px solid transparent; border-radius: 4px; cursor: pointer; white-space: nowrap; font-size: var(--fs-micro); font-variant-numeric: tabular-nums;
  color: var(--tone); background: color-mix(in srgb, var(--tone) 14%, transparent);
}
/* nothing ran to an end: an outline, as in every block */
.place.pending, .place.killed { background: none; border-color: color-mix(in srgb, var(--tone) 55%, transparent); }
.place:hover { background: color-mix(in srgb, var(--tone) 26%, transparent); }
.place.mate { border: 1px dashed rgb(var(--v-theme-on-surface)); }
.place.on { outline: 2px solid rgb(var(--v-theme-on-surface)); outline-offset: 0; }
.place:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); outline-offset: 1px; }
.bands { position: absolute; inset: auto 0 0; display: flex; gap: 1px; height: 4px; }
.bands > span { flex: 1; box-sizing: border-box; }
</style>
