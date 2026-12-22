<template>
  <!-- A step's runs. Cells whose params make a table are drawn as that
       table; the picked cell's shards, or the cells it shares a job with, are
       said under it. Otherwise one row per cell. Cells are told apart by the params
       they differ in, each in its own column (the state stands before them:
       it must not scroll away); a cell in shards has them side
       by side in its row; cells packed into one scheduler job stand under
       that job, in the order it runs them. -->
  <div class="step-runs">
    <template v-if="grid && !lone">
      <CellGridView :grid="grid" :selected="selected" :failing="failing" :now="now" @select="(id) => emit('select', id)" />
      <div v-if="sharing" class="note">{{ t('graph.same_job', { n: sharing }) }}</div>
    </template>
    <!-- the shards of the only cell, or of the one picked in the table -->
    <div v-if="strip" class="shards roomy" role="group">
      <button
        v-for="r in strip.runs" :key="r.id" type="button" class="shard" :class="{ on: r.id === selected, 'flash-fail': failing.has(r.id) }"
        :aria-pressed="r.id === selected" :aria-label="shardLabel(r)" @click="emit('select', r.id)"
      >
        <span class="band" :style="blockStyle('task', displayStatus(r))" />
        <span class="shard-line"><StatusGlyph :status="displayStatus(r)" :still="r.stale" /><span class="i">{{ (r.shard_index ?? 0) + 1 }}/{{ r.shard_count }}</span></span>
        <span class="shard-state" :style="{ color: css(r) }">{{ stateOf(r) }}</span>
      </button>
    </div>
    <div v-if="!grid && !lone" class="scroll">
      <table>
        <thead v-if="columns.length">
          <tr>
            <th /><th /><th />
            <th v-for="c in columns" :key="c.name" :title="c.prefix || undefined">{{ c.name }}</th>
            <th class="fill" />
          </tr>
        </thead>
        <tbody v-for="(g, i) in groups" :key="i" :class="{ job: g.job }">
          <tr v-if="g.job" class="job-head">
            <td :colspan="columns.length + 4">
              {{ t('graph.one_job', { n: g.cells.reduce((n, c) => n + c.runs.length, 0) }) }}
              <span v-if="g.cells[0].runs[0].external_id" class="mono">{{ g.cells[0].runs[0].external_id }}</span>
            </td>
          </tr>
          <tr
            v-for="c in g.cells" :key="c.key" class="row"
            :class="{ on: c.runs.some((r) => r.id === selected), 'flash-fail': c.runs.some((r) => failing.has(r.id)) }"
            :tabindex="c.runs.length > 1 ? undefined : 0" :aria-current="c.runs.some((r) => r.id === selected) || undefined"
            @click="pick(c)" @keydown.enter.self="pick(c)"
          >
            <td class="mark"><StatusGlyph :status="worst(c)" :still="c.runs[0].stale" /></td>
            <td class="num">{{ c.cell ? `#${c.cell}` : columns.length ? '' : c.runs[0].id }}</td>
            <td class="when">
              <span v-if="c.runs.length > 1" class="shards" role="group">
                <button
                  v-for="r in c.runs" :key="r.id" type="button" class="shard" :class="{ on: r.id === selected }" :aria-pressed="r.id === selected"
                  :aria-label="shardLabel(r)" :title="shardLabel(r)" @click.stop="emit('select', r.id)"
                >
                  <span class="band" :style="blockStyle('task', displayStatus(r))" /><span class="i">{{ (r.shard_index ?? 0) + 1 }}</span>
                </button>
              </span>
              <span v-else :style="{ color: css(c.runs[0]) }">{{ stateOf(c.runs[0]) }}</span>
            </td>
            <td v-for="col in columns" :key="col.name" class="val" :title="valueText(c.runs[0].params?.[col.name])">{{ middleEllipsis(valueText(c.runs[0].params?.[col.name]).slice(col.prefix.length), 42) }}</td>
            <td class="fill" />
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import StatusGlyph from '@/components/StatusGlyph.vue'
import { blockStyle, statusStyle } from '@/components/statusGrammar'
import { useCancelling } from '@/composables/useCancelling'
import { ablationColumns, valueText } from '@/utils/ablation'
import { cellGrid } from '@/utils/cellGrid'
import { groupRuns, type CellRuns } from '@/utils/cellRuns'
import { lookFirst, runSeconds } from '@/utils/flowGraph'
import { middleEllipsis } from '@/utils/middleEllipsis'
import { formatDuration } from '@/utils/relativeTime'
import type { RunView } from '@/types/api'
import CellGridView from './CellGrid.vue'

const props = defineProps<{
  /** the step's runs, in plan order */
  runs: RunView[]
  selected: string
  failing: Set<string>
  now: number
}>()
const emit = defineEmits<{ select: [id: string] }>()
const { t } = useI18n()
const { displayStatus } = useCancelling()

// What needs a look comes first; inside a job the order is the job's own.
const groups = computed(() => {
  const all = groupRuns(props.runs)
  const at = new Map(lookFirst(props.runs).map((r, i) => [r.id, i]))
  const first = (cells: CellRuns[]) => Math.min(...cells.flatMap((c) => c.runs.map((r) => at.get(r.id)!)))
  return all.sort((a, b) => first(a.cells) - first(b.cells))
})
const lone = computed(() => {
  const cells = groups.value.flatMap((g) => g.cells)
  return cells.length === 1 && cells[0].runs.length > 1 ? cells[0] : null
})
// The params the runs differ in: columns of the plain list.
const columns = computed(() => ablationColumns(props.runs.map((r) => ({ params: r.params ?? {} }))).columns)
const grid = computed(() => cellGrid(props.runs))
const picked = computed(() => groups.value.flatMap((g) => g.cells.map((c) => ({ g, c }))).find((x) => x.c.runs.some((r) => r.id === props.selected)))
const strip = computed(() => lone.value ?? (grid.value && (picked.value?.c.runs.length ?? 0) > 1 ? picked.value!.c : null))
/** how many other cells run in the picked one's scheduler job */
const sharing = computed(() => (picked.value?.g.job ? picked.value.g.cells.length - 1 : 0))

const worst = (c: CellRuns) => displayStatus(lookFirst(c.runs)[0])
const css = (r: RunView) => statusStyle('task', displayStatus(r)).css
function pick(c: CellRuns) { emit('select', c.runs.find((r) => r.id === props.selected)?.id ?? lookFirst(c.runs)[0].id) }
function stateOf(r: RunView): string {
  const word = t(r.status === 'pending' && r.waiting ? 'status.task.waiting' : 'status.task.' + displayStatus(r))
  const sec = runSeconds(r, props.now)
  return sec == null ? word : `${word} · ${formatDuration(sec)}`
}
const shardLabel = (r: RunView) => `${t('run.shard_n', { i: (r.shard_index ?? 0) + 1, n: r.shard_count })} · ${stateOf(r)}`
</script>

<style scoped>
.step-runs { display: flex; flex-direction: column; gap: 8px; min-width: 0; }
.note { font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.scroll { max-height: calc(9 * var(--row-h)); overflow: auto; border-bottom: var(--border) solid rgb(var(--v-theme-outline-variant)); }
table { width: 100%; border-collapse: separate; border-spacing: 0; font-size: var(--fs-meta); }
th {
  position: sticky; top: 0; z-index: 1; padding: 4px 16px 4px 0; text-align: left; font-weight: 400; font-size: var(--fs-micro); white-space: nowrap;
  color: rgb(var(--v-theme-on-surface-variant)); background: rgb(var(--v-theme-surface));
  border-bottom: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
}
td { height: var(--row-h); padding: 0 16px 0 0; white-space: nowrap; border-bottom: var(--border-hairline) solid rgb(var(--v-theme-outline-variant)); }
tbody:last-child tr:last-child td { border-bottom: none; }
.row { cursor: pointer; }
.row:hover td { background: rgb(var(--v-theme-on-surface), 0.03); }
.row.on td { background: rgb(var(--v-theme-on-surface), 0.06); }
.row:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); outline-offset: -2px; }
.mark { width: 34px; padding: 0 8px 0 12px; }
.num, .mono { font-family: var(--font-mono); font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.val { max-width: 320px; overflow: hidden; text-overflow: ellipsis; font-variant-numeric: tabular-nums; }
.fill { width: 100%; padding: 0; }
.when { padding-right: 24px; font-variant-numeric: tabular-nums; }
/* one scheduler job: a rail down its left side */
.job-head td { height: 28px; padding-left: 12px; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
tbody.job td:first-child { border-left: 3px solid rgb(var(--v-theme-neutral), 0.65); }
tbody.job + tbody td { border-top: 0; }
/* shards: pieces of one block, touching */
.shards { display: inline-flex; border-radius: var(--radius); overflow: hidden; border: 1px solid rgb(var(--v-theme-outline-variant)); }
.shard {
  display: flex; flex-direction: column; align-items: center; min-width: 26px; padding: 0 0 2px; border: none; background: none; cursor: pointer;
  font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); font-variant-numeric: tabular-nums;
}
.shard + .shard { border-left: 1px solid rgb(var(--v-theme-outline-variant)); }
.shard:hover { background: rgb(var(--v-theme-on-surface), 0.04); }
.shard.on { background: rgb(var(--v-theme-on-surface), 0.1); color: rgb(var(--v-theme-on-surface)); }
.shard:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); outline-offset: -2px; }
.band { display: block; box-sizing: border-box; width: 100%; height: 5px; }
.shards.roomy { display: grid; grid-template-columns: repeat(auto-fit, minmax(120px, 1fr)); }
.roomy .shard { align-items: stretch; gap: 2px; padding: 0 12px 8px; text-align: left; font-size: var(--fs-meta); }
.roomy .band { width: auto; height: 8px; margin: 0 -12px 6px; }
.shard-line { display: flex; align-items: center; gap: 6px; }
.shard-state { font-size: var(--fs-micro); }
</style>
