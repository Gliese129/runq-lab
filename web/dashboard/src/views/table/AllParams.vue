<template>
  <!-- Everything a cell ran with, looked at when something seems off: the
       command, what every cell shares, and the params that only say how it
       ran (they make no cell). -->
  <div class="all-params">
    <section v-if="command">
      <div class="label">{{ t('plan.command') }}</div>
      <pre class="command">{{ command }}</pre>
    </section>
    <section v-if="same.length">
      <div class="label">{{ t('plan.fixed') }}</div>
      <div class="items"><span v-for="[k, v] in same" :key="k" :title="`${k} = ${v}`"><i>{{ k }}</i> {{ middleEllipsis(v, 56) }}</span></div>
    </section>
    <section v-for="g in how" :key="g.label">
      <div class="label">{{ t(g.label) }}</div>
      <div v-if="g.same.length" class="items"><span v-for="[k, v] in g.same" :key="k" :title="`${k} = ${v}`"><i>{{ k }}</i> {{ middleEllipsis(v, 56) }}</span></div>
      <AblationTable v-if="g.columns.length" class="mt-1" :rows="g.rows" :columns="g.columns" max-height="320px" />
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import AblationTable from '@/components/AblationTable.vue'
import { ablationColumns } from '@/utils/ablation'
import { middleEllipsis } from '@/utils/middleEllipsis'
import type { RunView } from '@/types/api'

const props = defineProps<{
  command?: string
  /** the params every cell shares */
  same: [string, string][]
  /** the run each cell shows, with its number */
  runs: { ordinal: number; run: RunView }[]
  /** param → script | infra | scheduler | both */
  use?: Record<string, string>
}>()
const { t } = useI18n()

const how = computed(() => ([['plan.infra', ['infra']], ['plan.scheduler', ['scheduler', 'both']]] as [string, string[]][]).flatMap(([label, uses]) => {
  const rows = props.runs.map(({ ordinal, run }) => ({
    ordinal, params: Object.fromEntries(Object.entries(run.params ?? {}).filter(([k]) => uses.includes(props.use?.[k] ?? 'script'))),
  }))
  if (!rows.some((r) => Object.keys(r.params).length)) return []
  const { columns, same } = ablationColumns(rows)
  // one cell: nothing to tell apart, everything is "the same"
  if (rows.length === 1) return [{ label, rows, columns: [], same: columns.map((c): [string, string] => [c.name, c.values[0] ?? '']) }]
  return [{ label, rows, columns, same }]
}))
</script>

<style scoped>
.all-params { display: flex; flex-direction: column; gap: 14px; padding: 4px 14px 14px; }
.label { font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); margin-bottom: 4px; }
.command {
  margin: 0; padding: 10px 12px; border-radius: var(--radius); background: rgb(var(--v-theme-on-surface), 0.04);
  font-family: var(--font-mono); font-size: var(--fs-micro); line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere;
}
.items { display: flex; flex-wrap: wrap; gap: 2px 20px; font-family: var(--font-mono); font-size: var(--fs-micro); line-height: 20px; }
.items i { font-style: normal; color: rgb(var(--v-theme-on-surface-variant)); margin-right: 4px; }
</style>
