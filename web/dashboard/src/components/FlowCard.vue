<template>
  <!-- A flow on its section's page: its latest run as a graph, and the
       tables it fills. -->
  <article class="flow-card" draggable="true" @dragstart="(e) => e.dataTransfer?.setData(FLOW_DRAG, flow.key)">
    <router-link class="top" :to="{ name: 'flow-run', params: { project: flow.project, flowRunId: run.id } }">
      <div class="head">
        <span class="name">{{ flow.flow }}</span>
        <span class="faint">#{{ run.seq }}</span>
        <StatusPhraseText class="phrase" :phrase="flowRunPhrase(run, t)" />
        <span class="faint when">{{ isStale(run) ? `◷ ${staleText(t, run.refreshed_at, relativeTime)}` : relativeTime(flow.last) }}</span>
      </div>
      <FlowRunFigure :run="run" />
    </router-link>
    <div v-if="flow.tables.length" class="tables">
      <router-link v-for="tb in flow.tables" :key="tb.id" class="table" :to="{ name: 'table', params: { project: flow.project, tableId: tb.id } }" :title="tb.description || tb.name">
        <v-icon size="14">mdi-table</v-icon><span v-if="names.length" class="table-name">{{ tb.name }}</span><span class="faint">{{ t('graph.cells', { n: tb.cell_count }) }}</span>
        <TagChips :tags="tb.tags" :active="activeTags" />
      </router-link>
    </div>
  </article>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import FlowRunFigure from './FlowRunFigure.vue'
import StatusPhraseText from './StatusPhraseText.vue'
import TagChips from './TagChips.vue'
import { FLOW_DRAG } from '@/utils/drag'
import { tableNames, type FlowItem } from '@/utils/flows'
import { isStale, staleText } from '@/utils/freshness'
import { relativeTime } from '@/utils/relativeTime'
import { flowRunPhrase } from '@/utils/statusPhrase'

const props = defineProps<{ flow: FlowItem; activeTags?: string[] }>()
const { t } = useI18n()
const run = computed(() => props.flow.latest)
const names = computed(() => tableNames(props.flow.flow, props.flow.tables.map((x) => x.name)))
</script>

<style scoped>
.flow-card { border: 1px solid rgb(var(--v-theme-outline-variant)); border-radius: var(--radius-lg); background: rgb(var(--v-theme-surface)); min-width: 0; }
.top { display: flex; flex-direction: column; gap: 12px; padding: 14px 18px; color: inherit; text-decoration: none; border-radius: var(--radius-lg); }
.top:hover .name { text-decoration: underline; text-underline-offset: 3px; text-decoration-thickness: 1px; }
.top:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); }
.head { display: flex; align-items: baseline; flex-wrap: wrap; gap: 2px 10px; }
.name { font-weight: 500; min-width: 0; overflow-wrap: anywhere; }
.faint { font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.phrase { font-size: var(--fs-meta); }
.when { margin-left: auto; white-space: nowrap; }
.tables { border-top: 1px solid rgb(var(--v-theme-outline-variant)); padding: 4px 8px; }
.table {
  display: flex; align-items: center; gap: 8px; min-height: var(--row-h); padding: 0 10px; border-radius: var(--radius);
  font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface)); text-decoration: none;
}
.table:hover { background: rgb(var(--v-theme-on-surface), 0.04); }
.table-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.table .v-icon { color: rgb(var(--v-theme-on-surface-variant)); }
</style>
