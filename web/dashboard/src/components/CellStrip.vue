<template>
  <!-- The experiment's progress in two dimensions: a column per cell, in
       the plan's order (not sorted by outcome, so a column stays where its
       row is). The top block is the version the cell shows; its other
       versions sit under it, lighter. Queued and killed are outlines. A
       column opens its cell. Past MAX cells it falls back to the bar. -->
  <div v-if="cells.length <= MAX" class="cell-strip" role="group" :aria-label="label">
    <button
      v-for="c in columns" :key="c.name" type="button" class="col"
      :title="titleOf(c)" :aria-label="titleOf(c)" @click="emit('open', c.name)"
    >
      <span v-for="b in c.blocks" :key="b.id" :style="blockStyle('task', b.status, { old: b.old })" />
    </button>
  </div>
  <SegmentedProgress v-else :counts="counts" :height="6" />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { TaskCountGroup, TaskView } from '@/types/api'
import type { CellView } from '@/utils/jobCells'
import { blockStyle } from './statusGrammar'
import { MAX_BLOCKS as MAX, stripColumns, type StripColumn } from './cellStrip'
import SegmentedProgress from './SegmentedProgress.vue'

const props = defineProps<{
  /** the experiment's cells, in the plan's order */
  cells: CellView[]
  /** the same cells as counts (the bar past MAX cells, the accessible name) */
  counts: TaskCountGroup
  /** the status to show for a version (overlays the local cancelling state) */
  statusOf?: (v: TaskView) => string
}>()
const emit = defineEmits<{ open: [cell: string] }>()
const { t } = useI18n()

const columns = computed(() => stripColumns(props.cells, props.statusOf))
const titleOf = (c: StripColumn) =>
  [c.name, ...c.blocks.map((b) => `v${b.version} ${t('status.task.' + b.status)}`)].join(' · ')
const label = computed(() => {
  const c = props.counts
  return t('progress.label', { completed: c.completed, failed: c.failed, running: c.running, unknown: c.unknown ?? 0, pending: c.pending, total: c.total }, c.total)
})
</script>

<style scoped>
.cell-strip { display: flex; align-items: flex-start; gap: 3px; }
.col {
  flex: 1; max-width: 48px; min-width: 0; display: flex; flex-direction: column; gap: 3px;
  padding: 0; border: none; background: none; cursor: pointer;
}
.col > span { height: 6px; border-radius: 2px; box-sizing: border-box; }
.col:hover > span:first-child, .col:focus-visible > span:first-child { outline: 1.5px solid rgb(var(--v-theme-on-surface), 0.45); outline-offset: 1px; }
.col:focus-visible { outline: none; }
</style>
