<template>
  <!-- The static ablation table: a row per cell, a column per param that
       differs, values as labels that keep one colour down their column.
       What a cell ran as, and how that went, is the run layer's. -->
  <div class="ablation" :style="{ maxHeight }">
    <table>
      <thead>
        <tr>
          <th v-if="$slots.lead" class="lead" />
          <th scope="col" class="num">{{ rows.some((r) => r.ordinal) ? '#' : '' }}</th>
          <th v-for="c in columns" :key="c.name" scope="col">
            {{ c.name }}<span v-if="c.prefix" class="prefix" :title="c.prefix">{{ middleEllipsis(c.prefix, 28) }}</span>
          </th>
          <slot name="head" />
        </tr>
      </thead>
      <tbody>
        <tr v-for="(r, i) in rows" :key="r.ordinal" :class="{ dim: dim?.[i], on: current === i, pick: pickable }" @click="pickable && emit('pick', i)">
          <td v-if="$slots.lead" class="lead"><slot name="lead" :row="r" :index="i" /></td>
          <td class="num"><span class="n">{{ r.ordinal || '' }}</span><span v-if="r.ordinal === baseline" class="base">{{ t('table.baseline') }}</span></td>
          <td v-for="c in columns" :key="c.name">
            <span v-if="text(r, c)" class="val" :class="tone(r, c)" :title="c.prefix ? valueText(r.params[c.name]) : undefined">{{ text(r, c) }}</span>
          </td>
          <slot name="row" :row="r" :index="i" />
        </tr>
      </tbody>
    </table>
  </div>
</template>

<script setup lang="ts" generic="R extends AblationRow">
import { useI18n } from 'vue-i18n'
import { middleEllipsis } from '@/utils/middleEllipsis'
import { valueText, type AblationColumn, type AblationRow } from '@/utils/ablation'

withDefaults(defineProps<{
  rows: R[]
  columns: AblationColumn[]
  /** the baseline cell's number */
  baseline?: number
  /** per row: shown faded (a draft's reused runs) */
  dim?: boolean[]
  maxHeight?: string
  /** rows can be picked (a draft shows the picked one's command) */
  pickable?: boolean
  current?: number
}>(), { baseline: undefined, dim: undefined, maxHeight: 'none', pickable: false, current: -1 })
const emit = defineEmits<{ pick: [index: number] }>()
const { t } = useI18n()

const text = (r: R, c: AblationColumn) => valueText(r.params[c.name]).slice(c.prefix.length)
const tone = (r: R, c: AblationColumn) => {
  const slot = c.slots?.get(valueText(r.params[c.name]))
  return slot === undefined ? 'grey' : `tone-${slot}`
}
</script>

<style scoped>
.ablation { overflow: auto; }
table { width: 100%; border-collapse: separate; border-spacing: 0; font-size: var(--fs-meta); }
th, :slotted(th) {
  position: sticky; top: 0; z-index: 1; padding: 8px 12px; text-align: left; white-space: nowrap; background: rgb(var(--v-theme-surface));
  font-weight: 500; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); border-bottom: 1px solid rgb(var(--v-theme-outline-variant));
  box-shadow: 1px 0 0 rgb(var(--v-theme-surface)); /* no seam between sticky cells */
}
.prefix { display: block; font-family: var(--font-mono); font-weight: 400; }
td, :slotted(td) { height: var(--row-h); padding: 2px 12px; border-bottom: 1px solid rgb(var(--v-theme-outline-variant), 0.6); white-space: nowrap; }
tbody tr:last-child td, tbody tr:last-child :slotted(td) { border-bottom: none; }
tr.pick { cursor: pointer; }
tr.pick:hover td, tr.pick:hover :slotted(td) { background: rgb(var(--v-theme-on-surface), 0.03); }
tr.on td, tr.pick.on:hover td, tr.on :slotted(td), tr.pick.on:hover :slotted(td) { background: rgb(var(--v-theme-on-surface), 0.06); }
tr.dim .val, tr.dim .n { opacity: 0.45; }
.lead, .num { width: 1%; padding-right: 4px; }
.n { font-family: var(--font-mono); font-size: var(--fs-micro); font-variant-numeric: tabular-nums; color: rgb(var(--v-theme-on-surface-variant)); }
.base { margin-left: 8px; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.val {
  display: inline-block; max-width: 42ch; overflow: hidden; text-overflow: ellipsis; vertical-align: middle;
  padding: 2px 8px; border-radius: var(--radius-sm); font-family: var(--font-mono); font-size: var(--fs-micro); line-height: 18px;
}
/* Values borrow the project hues: none of them is a state's colour. */
.grey { color: rgb(var(--v-theme-on-surface)); background: rgb(var(--v-theme-on-surface), 0.06); }
.tone-0 { --tone: var(--v-theme-project-0); }
.tone-1 { --tone: var(--v-theme-project-1); }
.tone-2 { --tone: var(--v-theme-project-2); }
.tone-3 { --tone: var(--v-theme-project-4); }
.tone-4 { --tone: var(--v-theme-project-3); }
[class*='tone-'] { color: color-mix(in srgb, rgb(var(--tone)) 82%, rgb(var(--v-theme-on-surface))); background: rgb(var(--tone), 0.13); }
</style>
