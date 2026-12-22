<template>
  <!-- Results: the project's views of this table, the default views laid out
       from its records, and the raw records one click away. -->
  <div>
    <div v-if="saved.length || defaults.length" class="picks">
      <button v-for="v in saved" :key="v.name" type="button" class="pick" :class="{ on: v.name === picked }" @click="pick(v.name)">{{ v.title || v.name }}</button>
      <button v-if="defaults.length" type="button" class="pick" :class="{ on: picked === DEFAULT }" @click="pick(DEFAULT)">{{ t('views.default_views') }}</button>
      <button type="button" class="pick" :class="{ on: picked === RAW }" @click="pick(RAW)">{{ t('views.raw_records') }}</button>
    </div>
    <DefaultViewBlock v-for="r in picked === DEFAULT ? defaults : []" :key="r.name" :result="r" :project="table.project" :table-id="table.id" />
    <template v-if="picked && picked !== DEFAULT && picked !== RAW">
      <ViewPanel :key="picked" :project="table.project" :name="picked" :jobs="[table.id]" :show-title="false">
        <template #custom="{ result }"><CustomView :project="table.project" :name="picked" :result="result" /></template>
        <template #charts="{ result, hidden }"><ViewCharts :project="table.project" :name="picked" :result="result" :jobs="[table.id]" :hidden="hidden" /></template>
      </ViewPanel>
      <router-link class="across" :to="{ name: 'view', params: { project: table.project, name: picked } }">{{ t('views.open_across_jobs') }} ↗</router-link>
    </template>
    <ResultsEmpty v-else-if="picked === RAW && !saved.length && raw.data.value?.n === 0" :project="table.project" />
    <RawResults
      v-else-if="picked === RAW"
      :res="raw.data.value ?? null" :loading="raw.isFetching.value" :error="raw.error.value ? String((raw.error.value as any)?.message ?? raw.error.value) : ''"
      :cell-names="cellNames" :layout-id="`${table.id}/raw`"
    />
    <v-skeleton-loader v-else-if="!picked" type="table" />
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useMetricKeysQuery, useTableDefaultViewsQuery, useTableResultsQuery } from '@/queries/useTableQueries'
import { useTableViewsQuery } from '@/queries/useViewQueries'
import ViewPanel from '@/components/views/ViewPanel.vue'
import ViewCharts from '@/components/views/ViewCharts.vue'
import CustomView from '@/components/views/CustomView.vue'
import DefaultViewBlock from '@/components/views/DefaultViewBlock.vue'
import { ablationColumns, cellLabel } from '@/utils/ablation'
import type { ExperimentView } from '@/types/api'
import RawResults from './RawResults.vue'
import ResultsEmpty from './ResultsEmpty.vue'

const props = defineProps<{ table: ExperimentView; live: boolean }>()
const { t } = useI18n()

const RAW = '__raw__'
const DEFAULT = '__default__'
const picked = ref('')
const byHand = ref(false)
function pick(name: string) { picked.value = name; byHand.value = true }

const keys = useMetricKeysQuery(() => props.table.id, () => true, () => props.live)
const savedQuery = useTableViewsQuery(() => props.table.project, () => props.table.id, () => keys.data.value ?? [])
// Views filed under this table's section, plus the project-level ones.
const saved = computed(() => (savedQuery.data.value ?? []).filter((v) => !v.in_section || v.in_section === props.table.section))
const defaultQuery = useTableDefaultViewsQuery(() => props.table.id, () => true, () => props.live)
const defaults = computed(() => defaultQuery.data.value?.views ?? [])
// A run is called by its cell: "#2 · lr 0.1".
const cellNames = computed(() => {
  const { columns } = ablationColumns(props.table.cells)
  return Object.fromEntries(props.table.cells.flatMap((c) => {
    const label = props.table.cells.length > 1 ? cellLabel(c.params, columns.slice(0, 4)) : ''
    const name = label ? `#${c.ordinal} · ${label}` : `#${c.ordinal}`
    return (c.shown ?? []).map((run) => [run, (c.shown?.length ?? 0) > 1 ? `${name} (${run})` : name])
  }))
})
const raw = useTableResultsQuery(() => props.table.id, () => picked.value === RAW, () => props.live)

// Once the views are known: a saved view first (made for this), else the
// default ones; a choice made by hand is kept.
const known = computed(() => savedQuery.isFetched.value && (defaultQuery.isFetched.value || defaultQuery.isError.value))
watch([saved, defaults, known], () => {
  if (!known.value) return
  if (byHand.value && (picked.value === RAW || (picked.value === DEFAULT && defaults.value.length))) return
  if (saved.value.some((v) => v.name === picked.value)) return
  picked.value = saved.value[0]?.name ?? (defaults.value.length ? DEFAULT : RAW)
}, { immediate: true })
</script>

<style scoped>
.picks { display: flex; flex-wrap: wrap; gap: 8px; margin-bottom: 14px; }
.pick {
  padding: 3px 10px; border-radius: var(--radius); cursor: pointer; background: none; font-family: inherit; font-size: var(--fs-meta);
  border: 1px solid rgb(var(--v-theme-outline-variant)); color: rgb(var(--v-theme-on-surface-variant));
}
.pick:hover { color: rgb(var(--v-theme-on-surface)); }
.pick.on { color: rgb(var(--v-theme-on-surface)); border-color: rgb(var(--v-theme-on-surface)); }
.across { display: inline-block; margin-top: 10px; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
</style>
