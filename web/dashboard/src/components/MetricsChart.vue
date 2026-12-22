<template>
  <div>
    <!-- One fixed-height frame hosts BOTH the canvas and the empty text:
         the two states share the same box, so neither data arrival nor an
         emptied selection can shift the layout. The canvas stays in flow
         (a chartless canvas is invisible); the empty message overlays it
         and carries the accessible text while there is nothing to show. -->
    <div class="chart-frame" :class="{ small }">
      <!-- role="img" only while a chart is actually drawn: an empty-named
           image is screen-reader noise. Two DISTINCT empty states: no data
           at all vs. data present but every series toggled off. -->
      <canvas
        ref="canvas"
        :role="hasChart ? 'img' : undefined"
        :aria-label="hasChart ? chartLabel : undefined"
        :aria-hidden="hasChart ? undefined : 'true'"
      />
      <div v-if="!hasChart" class="chart-empty text-caption text-on-surface-variant">
        <v-progress-circular v-if="loading" indeterminate size="18" width="2" />
        <template v-else-if="!blank">{{ t(keys.length ? 'task.no_metrics' : 'task.all_series_hidden') }}</template>
      </div>
    </div>
    <!-- A NaN/Inf reaches us as null and draws as a gap; say so, or a gap
         reads as "not logged" when the run actually diverged. -->
    <div v-for="n in nonFinite" :key="n.key" class="text-caption text-warning font-mono mt-1">
      {{ t('task.metric_nonfinite', { key: n.label, n: n.count, step: n.firstStep }) }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useTheme } from 'vuetify'
import { seriesColor, seriesDash } from '@/components/views/charts/chartGeom'
import type { RunCurve } from '@/types/api'
import { seriesLabels } from '@/utils/metricFacets'
import { Chart, LineController, LineElement, PointElement, LinearScale, Tooltip } from 'chart.js'

Chart.register(LineController, LineElement, PointElement, LinearScale, Tooltip)

/** The curves of the picked metrics. The picker, the names and the colours'
 *  legend are the caller's (RunCurves). */
const props = withDefaults(defineProps<{
  curves: RunCurve[]
  /** the colour slot of the first, when each has its own chart */
  first?: number
  small?: boolean
  loading?: boolean
  /** the caller says why there is nothing */
  blank?: boolean
}>(), { first: 0, small: false, loading: false, blank: false })

const { t } = useI18n()
const theme = useTheme()

const canvas = ref<HTMLCanvasElement>()
let chart: Chart | null = null

const keys = computed(() => props.curves.map((c) => c.key))
const labels = computed(() => seriesLabels(keys.value))
const hasChart = computed(() => props.curves.some((c) => c.step.length > 0))

const chartLabel = computed(() => t('task.metrics_chart', { keys: keys.value.join(', ') }))

// The curves with null (non-finite) values: how many and where first.
const nonFinite = computed(() => props.curves.flatMap((c) => {
  const at = c.value.flatMap((v, i) => (v === null ? [i] : []))
  return at.length ? [{ key: c.key, label: labels.value.get(c.key) ?? c.key, count: at.length, firstStep: c.step[at[0]] }] : []
}))

function buildDatasets() {
  const dark = theme.global.current.value.dark
  return props.curves.map((c, i) => ({
    label: labels.value.get(c.key) ?? c.key,
    data: c.step.map((x, j) => ({ x, y: c.value[j] })),
    borderColor: seriesColor(props.first + i, dark),
    backgroundColor: seriesColor(props.first + i, dark) + '20',
    borderDash: seriesDash(props.first + i),
    borderWidth: 1.5,
    // A sparse curve (an eval every 30 steps) shows where it was measured.
    pointRadius: c.step.length <= 20 ? 3 : 0,
    // Straight segments: a spline overshoots and draws values never recorded.
    tension: 0,
    fill: false,
  }))
}

function buildChart() {
  if (!canvas.value) return
  if (chart) { chart.destroy(); chart = null }
  const datasets = buildDatasets()
  if (datasets.length === 0) return

  chart = new Chart(canvas.value, {
    type: 'line',
    data: { datasets },
    options: {
      responsive: true,
      maintainAspectRatio: false,
      animation: { duration: 0 },
      scales: {
        x: { type: 'linear', title: { display: true, text: t('job.step'), font: { size: 11 } }, grid: { display: false } },
        // Grid/tick colors adapt to the active theme (dark grids were invisible).
        y: {
          grid: { color: theme.global.current.value.dark ? 'rgba(255,255,255,0.08)' : 'rgba(0,0,0,0.06)' },
          ticks: { color: theme.global.current.value.dark ? 'rgba(255,255,255,0.6)' : undefined },
        },
      },
      plugins: {
        legend: { display: false },
        // The values at one step: curves logged at different steps must not
        // be read side by side by their index.
        tooltip: {
          mode: 'nearest',
          axis: 'x',
          intersect: false,
          callbacks: { label: (c) => `${keys.value[c.datasetIndex] ?? c.dataset.label}: ${c.formattedValue}` },
        },
      },
      interaction: { mode: 'nearest', axis: 'x', intersect: false },
    },
  })
}

// A poll brings new arrays: update in place while the lines are the same, so
// the hover survives; rebuild when the lines change.
watch(() => props.curves, () => {
  if (!hasChart.value) {
    if (chart) { chart.destroy(); chart = null }
    return
  }
  const datasets = buildDatasets()
  if (chart && chart.data.datasets.length === datasets.length
      && chart.data.datasets.every((d, i) => d.label === datasets[i].label)) {
    chart.data.datasets.forEach((d, i) => { d.data = datasets[i].data })
    chart.update('none')
  } else {
    buildChart()
  }
})

// Colours are read when the chart is built.
watch(() => theme.global.name.value, () => {
  if (chart) buildChart()
})

onMounted(() => { if (hasChart.value) buildChart() })
onUnmounted(() => { if (chart) chart.destroy() })
</script>

<style scoped>
.chart-frame {
  position: relative;
  height: 300px;
}
.chart-frame.small { height: 180px; }
.chart-frame canvas {
  display: block;
  width: 100%;
  height: 100%;
}
.chart-empty {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
}
</style>
