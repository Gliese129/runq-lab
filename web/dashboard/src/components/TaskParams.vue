<template>
  <!-- A version's params as two compact lists. On top what makes this cell
       this cell: the script params it sets differently from the baseline,
       one `key = value` a line (for the baseline itself: the params the
       cells vary). Under it, folded, everything else — the params it shares
       with the baseline and the scheduler's (walltime, group …; the
       server's param_use says which) — as a plain two-column list. A long
       value (a path) is cut in the middle; hover has it whole. -->
  <div class="params">
    <div class="text-subtitle-2 mb-1">{{ t('submit.parameters') }}</div>
    <template v-if="top.length">
      <div class="label">{{ baseline ? t('task.params_differ') : t('task.params_vary') }}</div>
      <div class="top">
        <div v-for="r in top" :key="r.key" class="line font-mono">
          <span class="k">{{ r.key }}</span><span class="eq">=</span><span class="v" :title="whole(r.text)">{{ short(r.text) }}</span>
          <span v-if="r.base !== undefined" class="was" :title="whole(r.base)">{{ t('task.params_baseline_value', { v: short(r.base) }) }}</span>
        </div>
      </div>
    </template>
    <details v-if="rest.length || infra.length || scheduler.length" class="rest" :open="!top.length">
      <summary>{{ restSummary }}</summary>
      <div v-if="rest.length" class="cols font-mono">
        <div v-for="r in rest" :key="r.key" class="line">
          <span class="k">{{ r.key }}</span><span class="eq">=</span><span class="v" :title="whole(r.text)">{{ short(r.text) }}</span>
        </div>
      </div>
      <template v-if="infra.length">
        <div class="label" :title="t('plan.infra_hint')">{{ t('plan.infra') }}</div>
        <div class="cols font-mono">
          <div v-for="r in infra" :key="r.key" class="line">
            <span class="k">{{ r.key }}</span><span class="eq">=</span><span class="v" :title="whole(r.text)">{{ short(r.text) }}</span>
          </div>
        </div>
      </template>
      <template v-if="scheduler.length">
        <div class="label" :title="t('task.params_scheduler_hint')">{{ t('task.params_scheduler') }}</div>
        <div class="cols font-mono">
          <div v-for="r in scheduler" :key="r.key" class="line">
            <span class="k">{{ r.key }}</span><span class="eq">=</span><span class="v" :title="whole(r.text)">{{ short(r.text) }}</span>
            <span v-if="r.both" class="tag" :title="t('task.params_both_hint')">{{ t('task.params_both') }}</span>
          </div>
        </div>
      </template>
    </details>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { middleEllipsis } from '@/utils/middleEllipsis'

const props = defineProps<{
  params: Record<string, unknown>
  /** param → "script" | "infra" | "scheduler" | "both" (the server's param_use); a
   *  param it does not name is the script's */
  use?: Record<string, string>
  /** the baseline cell's params; absent when this version is the baseline's
   *  (or the experiment has one cell) */
  baseline?: Record<string, unknown>
  /** script params whose value differs between the experiment's cells: what
   *  the baseline's own page lists on top */
  swept: Set<string>
}>()
const { t } = useI18n()

const VALUE_MAX = 56
const short = (s: string) => middleEllipsis(s, VALUE_MAX)
const whole = (s: string) => (s.length > VALUE_MAX ? s : undefined)

function text(v: unknown): string {
  if (v === null || v === undefined) return '∅'
  return typeof v === 'object' ? JSON.stringify(v) : String(v)
}

const rows = computed(() => Object.entries(props.params ?? {}).map(([key, v]) => {
  const use = props.use?.[key] ?? 'script'
  const differs = props.baseline ? text(props.baseline[key]) !== text(v) : props.swept.has(key)
  return { key, text: text(v), use, both: use === 'both', differs, base: props.baseline && differs ? text(props.baseline[key]) : undefined }
}).sort((a, b) => a.key.localeCompare(b.key)))
// A param the scheduler reads is the scheduler's even when the command
// names it too (a time budget): it says how the cell was queued.
const script = computed(() => rows.value.filter((r) => r.use === 'script'))
const top = computed(() => script.value.filter((r) => r.differs))
const rest = computed(() => script.value.filter((r) => !r.differs))
// Infra params reach the code but change only how the cell ran.
const infra = computed(() => rows.value.filter((r) => r.use === 'infra'))
const scheduler = computed(() => rows.value.filter((r) => r.use === 'scheduler' || r.use === 'both'))

const restSummary = computed(() => [
  rest.value.length ? t(props.baseline ? 'task.params_same' : 'task.params_rest', { n: rest.value.length }) : '',
  infra.value.length ? t('plan.n_infra', { n: infra.value.length }) : '',
  scheduler.value.length ? t('plan.n_sched', { n: scheduler.value.length }) : '',
].filter(Boolean).join(' · '))
</script>

<style scoped>
.label { margin: 6px 0 2px; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.line { display: flex; align-items: baseline; gap: 6px; min-width: 0; font-size: var(--fs-meta); line-height: 1.7; white-space: nowrap; }
.k { color: rgb(var(--v-theme-on-surface-variant)); }
.eq { color: rgb(var(--v-theme-on-surface-variant)); opacity: 0.6; }
.v { min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.top .v { font-weight: 500; color: rgb(var(--v-theme-on-surface)); }
.was { margin-left: 8px; font-family: var(--font-sans, inherit); font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.tag {
  font-family: var(--font-sans, inherit); font-size: var(--fs-micro); padding: 0 5px; border-radius: 6px;
  color: rgb(var(--v-theme-on-surface-variant)); border: 0.5px solid rgb(var(--v-theme-outline-variant));
}
.rest { margin-top: 8px; }
.rest > summary { cursor: pointer; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.rest > summary:hover { color: rgb(var(--v-theme-on-surface)); }
.cols { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 0 24px; margin-top: 4px; }
@media (max-width: 720px) { .cols { grid-template-columns: minmax(0, 1fr); } }
</style>
