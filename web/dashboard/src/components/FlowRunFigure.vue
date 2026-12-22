<template>
  <!-- A flow run in a card: its folded graph, or — nothing waits for
       anything — a block per run. -->
  <RunGraph v-if="graph" :nodes="nodes" :focus="openingStep(run.steps ?? [])" compact :still="isStale(run)" />
  <CellBlocks v-else :counts="run.runs" class="blocks" />
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import CellBlocks from './CellBlocks.vue'
import RunGraph from './RunGraph.vue'
import { hasEdges, openingStep, stepNodes } from '@/utils/flowGraph'
import { isStale } from '@/utils/freshness'
import type { FlowRunSummary } from '@/types/api'

const props = defineProps<{ run: FlowRunSummary }>()
const { t } = useI18n()
const graph = computed(() => hasEdges(props.run.steps))
const nodes = computed(() => stepNodes(props.run.steps ?? [], null, t, 0))
</script>

<style scoped>
.blocks { padding: 4px 0; }
</style>
