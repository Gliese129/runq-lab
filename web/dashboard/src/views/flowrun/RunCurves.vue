<template>
  <!-- The picked metrics drawn on the left; every metric with its latest
       value on the right, where a click draws it. The pick is kept per
       project in this browser. -->
  <div class="curves">
    <div class="body">
      <section class="drawn">
        <header>
          <h4>{{ t('run.curves_drawn') }}</h4>
          <v-spacer />
          <div v-if="drawn.length > 1" class="seg" role="group">
            <button type="button" :class="{ on: !curvesApart }" @click="curvesApart = false">{{ t('run.curves_together') }}</button>
            <button type="button" :class="{ on: curvesApart }" @click="curvesApart = true">{{ t('run.curves_apart') }}</button>
          </div>
          <button v-if="drawn.length" type="button" class="link" @click="save([])">{{ t('run.curves_clear') }}</button>
        </header>
        <div v-if="!curvesApart || drawn.length < 2">
          <ul v-if="drawn.length" class="legend">
            <li v-for="(k, i) in drawn" :key="k" :title="k">
              <i :style="{ background: colour(i) }" /><span class="name">{{ k }}</span><b>{{ latest(k) }}</b>
              <button type="button" :aria-label="t('run.curves_drop', { name: k })" @click="toggle(k)">×</button>
            </li>
          </ul>
          <MetricsChart :curves="curvesOf(drawn)" :loading="loading" :blank="!!error" />
        </div>
        <div v-else class="apart">
          <div v-for="(k, i) in drawn" :key="k" class="one">
            <ul class="legend">
              <li :title="k">
                <i :style="{ background: colour(i) }" /><span class="name">{{ k }}</span><b>{{ latest(k) }}</b>
                <button type="button" :aria-label="t('run.curves_drop', { name: k })" @click="toggle(k)">×</button>
              </li>
            </ul>
            <MetricsChart :curves="curvesOf([k])" :first="i" :loading="loading" :blank="!!error" small />
          </div>
        </div>
        <div v-if="error" class="quiet error">{{ error }}</div>
        <div v-if="picked.length > drawn.length" class="quiet">{{ t('task.metric_capped', { shown: drawn.length, total: picked.length }) }}</div>
      </section>
      <LatestMetrics class="all" :metrics="metrics" :colours="colours" @toggle="toggle" @draw="draw" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useTheme } from 'vuetify'
import LatestMetrics from '@/components/LatestMetrics.vue'
import MetricsChart from '@/components/MetricsChart.vue'
import { seriesColor } from '@/components/views/charts/chartGeom'
import { usePreferences } from '@/composables/usePreferences'
import { useRunCurvesQuery } from '@/queries/useRunQueries'
import type { RunCurve } from '@/types/api'
import { shortNumber } from '@/utils/numText'
import { initialSelection, metricNumber, selectNames } from '@/utils/metricFacets'

const props = defineProps<{
  runId: string
  active: boolean
  /** the latest value of every metric the run logged */
  metrics: Record<string, number | null>
  project: string
}>()
const { t } = useI18n()
const theme = useTheme()
const { getCurvePicks, setCurvePicks, curvesApart } = usePreferences()

// More lines than this cannot be told apart.
const MAX_LINES = 12

const names = computed(() => new Set(Object.keys(props.metrics)))
const latest = (k: string) => shortNumber(metricNumber(props.metrics[k]))

// What was chosen for this project. A run that logs none of it starts from
// a guess, which is not saved; what it lacks stays chosen for the others.
const saved = computed(() => getCurvePicks(props.project))
const picked = computed(() => {
  const here = (saved.value ?? []).filter((k) => names.value.has(k))
  if (here.length || saved.value?.length === 0) return here
  const all = [...names.value].sort()
  return selectNames(all, initialSelection(all))
})
const drawn = computed(() => picked.value.slice(0, MAX_LINES))
const query = useRunCurvesQuery(() => props.runId, drawn, () => props.active)
// What was read stays, so adding a metric or a failed poll clears no line.
const byKey = shallowRef(new Map<string, RunCurve>())
watch(query.data, (cs) => { if (cs) byKey.value = new Map([...byKey.value, ...cs.map((c) => [c.key, c] as const)]) }, { immediate: true })
/** In the picks' order, so a line keeps its colour; empty while it loads. */
const curvesOf = (keys: string[]): RunCurve[] => keys.map((k) => byKey.value.get(k) ?? { key: k, step: [], value: [] })
const loading = computed(() => query.isFetching.value && drawn.value.some((k) => !byKey.value.has(k)))
const error = computed(() => (query.error.value ? String((query.error.value as { message?: string }).message ?? query.error.value) : ''))

const colour = (i: number) => seriesColor(i, theme.global.current.value.dark)
const colours = computed(() => new Map(picked.value.map((k, i) => [k, i < MAX_LINES ? colour(i) : 'currentColor'])))

function save(here: string[]) {
  const elsewhere = here.length ? (saved.value ?? []).filter((k) => !names.value.has(k)) : []
  setCurvePicks(props.project, [...here, ...elsewhere])
}
const toggle = (k: string) => save(picked.value.includes(k) ? picked.value.filter((p) => p !== k) : [...picked.value, k])
const draw = (ks: string[]) => save(ks)
</script>

<style scoped>
.curves { container-type: inline-size; }
.body { display: flex; flex-direction: column; gap: 16px; }
.drawn { min-width: 0; padding: 10px 14px 14px; border: 1px solid rgb(var(--v-theme-outline-variant)); border-radius: var(--radius-lg); background: rgb(var(--v-theme-surface)); }
.drawn header { display: flex; align-items: center; gap: 12px; min-height: 30px; }
h4 { font-size: var(--fs-meta); font-weight: 500; }
.all { min-width: 0; }
@container (min-width: 860px) {
  .body { display: grid; grid-template-columns: minmax(0, 1fr) 340px; align-items: start; gap: 24px; }
}
.legend { display: flex; flex-wrap: wrap; gap: 2px 16px; margin: 4px 0 8px; padding: 0; list-style: none; font-size: var(--fs-micro); }
.legend li { display: inline-flex; align-items: center; gap: 6px; min-width: 0; max-width: 100%; }
.legend i { flex: none; width: 12px; height: 3px; border-radius: 2px; }
.legend .name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: rgb(var(--v-theme-on-surface-variant)); }
.legend b { font-family: var(--font-mono); font-weight: 500; }
.legend button { padding: 0 2px; border: none; background: none; cursor: pointer; font-size: var(--fs-meta); line-height: 1; color: rgb(var(--v-theme-on-surface-variant)); }
.legend button:hover { color: rgb(var(--v-theme-on-surface)); }
.apart { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 300px), 1fr)); gap: 12px 20px; }
.one { min-width: 0; }
.seg { display: inline-flex; gap: 2px; padding: 2px; border-radius: var(--radius); background: rgb(var(--v-theme-on-surface), 0.06); }
.seg button { padding: 2px 8px; border: none; border-radius: var(--radius-sm); background: none; cursor: pointer; font: inherit; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.seg button.on { background: rgb(var(--v-theme-surface)); color: rgb(var(--v-theme-on-surface)); }
.link { border: none; background: none; padding: 0; cursor: pointer; font: inherit; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.link:hover { color: rgb(var(--v-theme-on-surface)); }
.quiet { margin-top: 6px; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.quiet.error { color: rgb(var(--v-theme-error)); }
</style>
