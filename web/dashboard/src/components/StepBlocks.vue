<template>
  <!-- A step's runs in one row: a block is a cell; a block with cuts is a
       cell in shards; blocks inside an outline ride in one scheduler job,
       left to right. Cells that make a table (`matrix`) stand as one. Too many to tell apart: one bar. -->
  <span v-if="matrix" class="matrix" :style="{ gridTemplateColumns: `repeat(${matrix[0].length}, minmax(0, 14px))` }" aria-hidden="true">
    <template v-for="(line, i) in matrix" :key="i">
      <span v-for="(c, j) in line" :key="j" class="cell"><span v-for="r in c?.runs" :key="r.id" class="piece" :style="blockStyle('task', r.status)" /></span>
    </template>
  </span>
  <span v-else-if="pieces <= MAX" class="step-blocks" aria-hidden="true">
    <span v-for="(g, i) in groups" :key="i" class="group" :class="{ job: g.job, lone }" :style="{ flexGrow: g.cells.length }">
      <span v-for="c in g.cells" :key="c.key" class="cell" :class="{ cut: c.runs.length > 1 }">
        <span v-for="r in c.runs" :key="r.id" class="piece" :style="blockStyle('task', r.status)" />
      </span>
    </span>
  </span>
  <SegmentedProgress v-else :counts="counts" :height="8" aria-hidden="true" />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { TaskCountGroup } from '@/types/api'
import type { CellRuns, RunGroup } from '@/utils/cellRuns'
import { blockStyle } from './statusGrammar'
import SegmentedProgress from './SegmentedProgress.vue'

const props = defineProps<{ groups: RunGroup[]; matrix?: (CellRuns | undefined)[][] }>()
/** Past this a block would be a sliver. */
const MAX = 28

const runs = computed(() => props.groups.flatMap((g) => g.cells.flatMap((c) => c.runs)))
const pieces = computed(() => runs.value.length)
/** one cell in shards: its block takes the whole row */
const lone = computed(() => props.groups.reduce((n, g) => n + g.cells.length, 0) === 1)
const counts = computed<TaskCountGroup>(() => {
  const n = (...s: string[]) => runs.value.filter((r) => s.includes(r.status)).length
  return {
    total: pieces.value, completed: n('success'), running: n('running', 'submitting'), failed: n('failed', 'killed'), killed: n('killed'),
    unknown: n('unknown'), pending: n('pending', 'paused'),
  }
})
</script>

<style scoped>
.step-blocks { display: flex; align-items: center; gap: 3px; height: 14px; }
/* a line is 8px and its gap 3: RunGraph counts on it */
.matrix { display: grid; gap: 3px; padding: 3px 0; }
.matrix .cell { width: auto; max-width: none; }
.group { display: flex; flex: 1 1 0; min-width: 0; gap: 3px; max-width: max-content; }
.group.job { padding: 2px; border: 1px solid rgb(var(--v-theme-on-surface-variant)); border-radius: 4px; }
/* shards touch: one block, cut */
.cell { display: flex; flex: 1 1 14px; width: 14px; max-width: 14px; min-width: 0; gap: 1px; height: 8px; border-radius: 2px; overflow: hidden; }
.cell.cut { flex-basis: 40px; width: 40px; max-width: 40px; }
.lone, .lone .cell { flex: 1; width: auto; max-width: none; }
.piece { flex: 1; min-width: 0; box-sizing: border-box; }
</style>
