<template>
  <!-- The plan as the backend lays it out: a row per cell, a column per
       param that varies (blank = same as the baseline), scheduler params
       apart. The draft page reviews a plan with it; the experiment page
       folds it under its Cells table as "all parameters". -->
  <div class="plan">
    <div class="plan-scroll">
      <table class="plan-table">
        <thead>
          <tr>
            <th class="run">{{ t('plan.run') }}</th>
            <th v-for="(c, j) in model.columns" :key="c" class="mono">
              {{ c }}<span v-if="prefixes[j]" class="prefix" :title="prefixes[j]">{{ t('plan.prefix_under', { p: middleEllipsis(prefixes[j], 28) }) }}</span>
            </th>
            <th v-for="k in schedCols" :key="'s:' + k" class="mono sched-col" :title="isInfra(k) ? t('plan.infra_hint') : t('plan.scheduler_hint')">
              {{ k }} <span class="sched-tag">{{ isInfra(k) ? t('plan.infra_tag') : t('plan.scheduler_tag') }}</span>
            </th>
            <th v-if="hasNotes">{{ t('plan.note') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(r, i) in model.rows" :key="r.run + i" :class="{ base: r.baseline, dim: !!dim?.[i] }">
            <td class="run">
              <span>{{ r.run }}</span>
              <span v-if="r.baseline" class="base-tag">{{ t('plan.baseline') }}</span>
              <span v-if="tags?.[i]" class="base-tag" :class="{ accent: accent?.[i] }">{{ tags[i] }}</span>
            </td>
            <td v-for="(c, j) in r.cells" :key="j" class="mono" :class="{ same: c.same, missing: c.missing }" :title="prefixes[j] && !c.same ? c.text : undefined">
              {{ c.same ? '' : prefixes[j] && !c.missing ? c.text.slice(prefixes[j].length) : c.text }}
            </td>
            <td v-for="k in schedCols" :key="'s:' + k" class="mono sched-col">{{ r.sched?.[k] ?? '' }}</td>
            <td v-if="hasNotes" class="note">
              <span v-if="r.needs_code.length">{{ t('plan.needs_code', { params: r.needs_code.join(', ') }) }}</span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <!-- How every cell runs: the command, what no cell changes, what only
         the scheduler reads (one that differs per cell is a column above). -->
    <dl v-if="command || model.fixed.length || schedFixed.length || infraFixed.length" class="setup">
      <template v-if="command">
        <dt>{{ t('plan.command') }}</dt><dd class="mono" :title="command">{{ command }}</dd>
      </template>
      <template v-if="model.fixed.length">
        <dt>{{ t('plan.fixed') }}</dt>
        <dd class="items"><span v-for="[k, v] in model.fixed" :key="k" class="mono item" :title="`${k} = ${v}`">{{ k }} = {{ middleEllipsis(v, 44) }}</span></dd>
      </template>
      <template v-if="infraFixed.length">
        <dt :title="t('plan.infra_hint')">{{ t('plan.infra') }}</dt>
        <dd class="items"><span v-for="[k, v] in infraFixed" :key="k" class="mono item" :title="`${k} = ${v}`">{{ k }} = {{ middleEllipsis(v, 44) }}</span></dd>
      </template>
      <template v-if="schedFixed.length">
        <dt :title="t('plan.scheduler_hint')">{{ t('plan.scheduler') }}</dt>
        <dd class="items"><span v-for="[k, v] in schedFixed" :key="k" class="mono item">{{ k }} = {{ v }}</span></dd>
      </template>
    </dl>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { PlanModel } from '@/types/api'
import { middleEllipsis } from '@/utils/middleEllipsis'
import { sharedPrefixes } from '@/utils/planColumns'

const props = defineProps<{
  /** the plan as the backend lays it out (rows in its order) */
  plan: PlanModel
  /** per-row label after the run name (an append's verdict) */
  tags?: Array<string | undefined>
  /** per-row: the label is the row's news (e.g. a new cell) */
  accent?: boolean[]
  /** per-row: shown faded (e.g. a cell an append skips) */
  dim?: boolean[]
  /** the command every cell runs (shown with the setup) */
  command?: string
}>()
const { t } = useI18n()

const model = computed(() => props.plan)
const hasNotes = computed(() => model.value.rows.some((r) => r.needs_code.length > 0))
// A scheduler param that differs between cells is a column of its own;
// the others are listed with the setup.
const schedCols = computed(() => model.value.scheduler_varies ?? [])
// Params that do not make a cell: infra (reaches the code, changes only how
// it runs) and external (only the scheduler reads it), listed apart.
const isInfra = (k: string) => !!model.value.infra?.includes(k)
const schedFixed = computed(() => model.value.scheduler.filter(([k]) => !schedCols.value.includes(k) && !isInfra(k)))
const infraFixed = computed(() => model.value.scheduler.filter(([k]) => !schedCols.value.includes(k) && isInfra(k)))
// A column of paths that share a long directory says it once, in the
// header; the cells keep only what differs (full path on hover).
const prefixes = computed(() => sharedPrefixes(model.value))
</script>

<style scoped>
.plan-scroll { overflow-x: auto; }
.plan-table { border-collapse: collapse; font-size: var(--fs-base); width: 100%; }
.plan-table th {
  text-align: left; font-weight: 500; font-size: var(--fs-meta); white-space: nowrap;
  color: rgb(var(--v-theme-on-surface-variant));
  padding: 6px 10px; border-bottom: 0.5px solid rgb(var(--v-theme-outline-variant));
}
.plan-table td { height: var(--row-h); padding: 0 10px; border-bottom: 0.5px solid rgb(var(--v-theme-outline-variant), 0.5); white-space: nowrap; }
.plan-table tr.base td { background: rgb(var(--v-theme-on-surface), 0.035); }
.mono { font-family: var(--font-mono); font-size: var(--fs-meta); }
.prefix { display: block; font-weight: 400; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.run { font-weight: 500; }
.base-tag {
  margin-left: 6px; font-size: var(--fs-micro); font-weight: 400; padding: 0 6px; border-radius: 999px;
  color: rgb(var(--v-theme-on-surface-variant)); border: 0.5px solid rgb(var(--v-theme-outline-variant));
}
.base-tag.accent { color: rgb(var(--v-theme-primary)); border-color: rgb(var(--v-theme-primary), 0.5); }
.plan-table tr.dim td { color: rgb(var(--v-theme-on-surface-variant)); }
.missing { color: rgb(var(--v-theme-on-surface-variant)); }
.note { font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.sched-col { color: rgb(var(--v-theme-on-surface-variant)); }
.sched-tag {
  font-family: var(--font-sans, inherit); font-size: var(--fs-micro); font-weight: 400; padding: 0 5px; margin-left: 2px;
  border-radius: 4px; border: 0.5px solid rgb(var(--v-theme-outline-variant));
}
.setup {
  display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 4px 14px; margin: 14px 0 0;
  font-size: var(--fs-meta);
}
.setup dt { color: rgb(var(--v-theme-on-surface-variant)); }
.setup dd { margin: 0; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.setup dd.items { display: flex; flex-wrap: wrap; gap: 2px 14px; white-space: normal; }
.setup .mono { font-size: var(--fs-micro); }
</style>
