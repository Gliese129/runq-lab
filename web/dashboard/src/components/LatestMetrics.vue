<template>
  <div>
    <div class="head"><h4>{{ t('run.metrics_all') }} <span>{{ names.length }}</span></h4><span>{{ t('run.metrics_hint') }}</span></div>
    <v-text-field
      v-if="names.length > FILTER_AT"
      v-model="filter"
      density="compact"
      variant="outlined"
      hide-details
      clearable
      :placeholder="t('task.metrics_filter_all', { n: names.length })"
      class="mb-2 metric-filter"
    />
    <button v-if="matched.length" type="button" class="draw" @click="emit('draw', matched)">{{ t('run.curves_draw_n', { n: matched.length }) }}</button>
    <div class="list">
    <!-- Names are paths: group by the parent ("V150/EN-plain"), list only
         the leaf under it. Many groups start folded so the card stays a
         summary, not a wall. -->
    <div v-if="shared" class="text-caption text-on-surface-variant font-mono mb-1">{{ shared }}</div>
    <div v-for="g in shownGroups" :key="g.path" class="metric-group">
      <button
        v-if="g.path"
        type="button"
        class="group-head text-caption font-mono"
        :aria-expanded="isOpen(g.path)"
        @click="toggle(g.path)"
      >
        <v-icon size="14">{{ isOpen(g.path) ? 'mdi-chevron-down' : 'mdi-chevron-right' }}</v-icon>
        <span class="group-path" :title="shared + g.path">{{ middleEllipsis(g.path, 34) }}</span>
        <span class="text-on-surface-variant">{{ g.rows.length }}</span>
      </button>
      <template v-if="!g.path || isOpen(g.path)">
        <button
          v-for="r in g.rows" :key="r.name" type="button" class="metric-row font-mono"
          :class="{ on: colours.has(r.name) }" :aria-pressed="colours.has(r.name)" @click="emit('toggle', r.name)"
        >
          <i class="dot" :style="colours.has(r.name) ? { background: colours.get(r.name), borderColor: colours.get(r.name) } : undefined" />
          <span class="metric-leaf" :title="r.name">{{ r.leaf }}</span>
          <span class="metric-val" :class="{ 'text-on-surface-variant': metrics[r.name] == null }" :title="fullValue(metrics[r.name])">
            {{ shortNumber(metricNumber(metrics[r.name])) }}
          </span>
        </button>
      </template>
    </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { metricNumber, groupByParent } from '@/utils/metricFacets'
import { middleEllipsis } from '@/utils/middleEllipsis'
import { shortNumber } from '@/utils/numText'

const props = defineProps<{
  metrics: Record<string, number | null>
  /** the drawn ones and their line colours */
  colours: Map<string, string>
}>()
const emit = defineEmits<{ toggle: [name: string]; draw: [names: string[]] }>()
const { t } = useI18n()

// Above this many metrics the list gets a filter box.
const FILTER_AT = 16
// Up to this many metrics every group starts open.
const OPEN_ALL_AT = 24

const filter = ref<string | null>('')
const names = computed(() => Object.keys(props.metrics))
const grouped = computed(() => groupByParent(names.value))
const shared = computed(() => grouped.value.shared)

const opened = ref(new Set<string>())
const closed = ref(new Set<string>())
// Many groups: the ones with a drawn metric start open. Read once, so a
// group does not close under the pointer when its last one is dropped.
const startOpen = new Set(grouped.value.groups.filter((g) => g.rows.some((r) => props.colours.has(r.name))).map((g) => g.path))
function defaultOpen(path: string) {
  return names.value.length <= OPEN_ALL_AT || startOpen.has(path)
}
function isOpen(path: string) {
  if (terms.value.length) return true
  if (opened.value.has(path)) return true
  if (closed.value.has(path)) return false
  return defaultOpen(path)
}
function toggle(path: string) {
  const open = isOpen(path)
  const o = new Set(opened.value)
  const c = new Set(closed.value)
  if (open) { o.delete(path); c.add(path) } else { c.delete(path); o.add(path) }
  opened.value = o
  closed.value = c
}

// "EN-plain acc" = both words, anywhere in the name.
const terms = computed(() => (filter.value ?? '').toLowerCase().split(/\s+/).filter(Boolean))
const hit = (name: string) => terms.value.every((q) => name.toLowerCase().includes(q))
const shownGroups = computed(() => (!terms.value.length ? grouped.value.groups
  : grouped.value.groups.map((g) => ({ ...g, rows: g.rows.filter((r) => hit(r.name)) })).filter((g) => g.rows.length)))
/** What the filter found, when it is few enough to draw at once. */
const matched = computed(() => {
  const found = terms.value.length ? names.value.filter((n) => hit(n)) : []
  return found.length <= 12 ? found : []
})

function fullValue(v: unknown) {
  return v == null ? undefined : String(v)
}
</script>

<style scoped>
.metric-filter :deep(.v-field__input) {
  min-height: 28px;
  padding-top: 0;
  padding-bottom: 0;
  font-size: var(--fs-meta);
}
.group-head {
  display: flex;
  align-items: center;
  gap: 4px;
  width: 100%;
  padding: 3px 2px;
  border-radius: 4px;
  color: rgb(var(--v-theme-on-surface));
  text-align: left;
}
.group-head:hover { background: rgb(var(--v-theme-on-surface), 0.05); }
.group-path {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.metric-row {
  display: flex;
  align-items: baseline;
  gap: 8px;
  padding: 2px 6px;
  font-size: var(--fs-meta);
}
.metric-row { width: 100%; border: none; border-radius: 4px; background: none; cursor: pointer; text-align: left; color: inherit; }
.metric-row:hover { background: rgb(var(--v-theme-on-surface), 0.05); }
.metric-row.on { background: rgb(var(--v-theme-on-surface), 0.07); }
.metric-row.on .metric-leaf { color: rgb(var(--v-theme-on-surface)); }
.dot { flex: none; align-self: center; width: 9px; height: 9px; border-radius: 50%; border: 1px solid rgb(var(--v-theme-on-surface), 0.35); }
.head { display: flex; align-items: baseline; justify-content: space-between; gap: 12px; margin-bottom: 8px; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.head h4 { font-size: var(--fs-meta); font-weight: 500; color: rgb(var(--v-theme-on-surface)); }
.head h4 span { font-weight: 400; color: rgb(var(--v-theme-on-surface-variant)); }
.draw { margin-bottom: 6px; padding: 0; border: none; background: none; cursor: pointer; font: inherit; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface)); text-decoration: underline; text-underline-offset: 3px; }
.list { max-height: 60vh; overflow-y: auto; }
.metric-leaf {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: rgb(var(--v-theme-on-surface-variant));
}
.metric-val {
  flex: none;
  font-variant-numeric: tabular-nums;
}
</style>
