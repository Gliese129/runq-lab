<template>
  <!-- Flows as rows: state, name, the tables it fills, a block per run of
       its latest run, when it last moved. -->
  <div class="row-list flow-rows">
    <router-link
      v-for="f in flows" :key="f.key" class="row-list-row flow-row" :class="{ 'flash-fail': flashingFlowRuns.has(f.latest.id), selected: f.key === selected }"
      :to="{ name: 'flow-run', params: { project: f.project, flowRunId: f.latest.id } }"
      draggable="true" @dragstart="(e: DragEvent) => e.dataTransfer?.setData(FLOW_DRAG, f.key)"
    >
      <StatusDot :status="f.latest.status" kind="job" :size="8" :still="isStale(f.latest)" />
      <span class="what">
        <span class="line"><span class="name">{{ f.flow }}</span><TagChips :tags="f.tags" :active="activeTags" /></span>
        <span v-if="f.latest.status !== 'done' || namesOf(f) || why?.get(f.key)" class="sub"><span v-if="why?.get(f.key)" class="why">{{ why.get(f.key) }}</span><StatusPhraseText v-if="f.latest.status !== 'done'" :phrase="flowRunPhrase(f.latest, t)" /><span v-if="namesOf(f)">{{ namesOf(f) }}</span></span>
      </span>
      <span v-if="showSection" class="rl-meta section">{{ f.section === 'unsorted' ? '' : f.section }}</span>
      <span class="rl-progress"><CellBlocks :counts="f.latest.runs" :max="8" /></span>
      <span class="rl-time">{{ isStale(f.latest) ? `◷ ${staleText(t, f.latest.refreshed_at, relativeTime)}` : relativeTime(f.last) }}</span>
    </router-link>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { flashingFlowRuns } from '@/composables/useFailureWatch'
import { FLOW_DRAG } from '@/utils/drag'
import { tableNames, type FlowItem } from '@/utils/flows'
import { isStale, staleText } from '@/utils/freshness'
import { relativeTime } from '@/utils/relativeTime'
import { flowRunPhrase } from '@/utils/statusPhrase'
import CellBlocks from './CellBlocks.vue'
import StatusDot from './StatusDot.vue'
import StatusPhraseText from './StatusPhraseText.vue'
import TagChips from './TagChips.vue'

defineProps<{ flows: FlowItem[]; showSection?: boolean; activeTags?: string[]; selected?: string; /** why a search found it, by flow key */ why?: Map<string, string> }>()
const { t } = useI18n()
const namesOf = (f: FlowItem) => tableNames(f.flow, f.tables.map((x) => x.name)).join(' · ')
</script>

<style scoped>
.flow-row { grid-template-columns: 10px minmax(0, 1fr) auto 132px minmax(72px, auto); padding-top: 6px; padding-bottom: 6px; }
.flow-row.selected { background: rgb(var(--v-theme-on-surface), 0.06); }
.what { min-width: 0; }
.line { display: flex; align-items: center; gap: 8px; min-width: 0; }
.name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sub { display: flex; gap: 10px; min-width: 0; overflow: hidden; white-space: nowrap; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.sub .why { flex: none; max-width: 70%; font-family: var(--font-mono); font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface)); }
.sub > * { min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.section { max-width: 180px; overflow: hidden; text-overflow: ellipsis; }
:global(.appearance-density-compact) .flow-row { padding-top: 0; padding-bottom: 0; }
:global(.appearance-density-compact .flow-row .sub) { display: none; }
@media (max-width: 760px) {
  .flow-row { grid-template-columns: 10px minmax(0, 1fr) auto; }
  .section, .rl-progress { display: none; }
}
</style>
