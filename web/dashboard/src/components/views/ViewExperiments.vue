<template>
  <!-- The tables a view reads, as one tag beside its name: how many, how
       many have data here, and warnings. It opens the list, where tables are
       taken out and put in. -->
  <button type="button" class="tables-tag" :class="{ warn: warned }" :title="t('views.manage')" @click="open = true">
    <v-icon size="14">mdi-table</v-icon>
    <template v-if="selected.length">
      <span>{{ t('views.n_experiments', { n: selected.length }) }}</span>
      <span v-if="empty.length" class="part">{{ t('views.n_with_data', { n: selected.length - empty.length }) }}</span>
      <span v-if="warned" class="part">{{ t('views.n_warnings', { n: warned }) }}</span>
    </template>
    <span v-else>{{ t('views.add_job') }}</span>
  </button>

  <v-dialog v-model="open" max-width="680" scrollable>
    <v-card class="tables">
      <div class="head">
        <h2>{{ t('views.tables_read') }}</h2>
        <v-btn size="small" variant="text" icon :aria-label="t('common.close')" @click="open = false"><v-icon size="18">mdi-close</v-icon></v-btn>
      </div>
      <label v-if="tables.length > 6" class="find">
        <v-icon size="16">mdi-magnify</v-icon><input v-model="filter" :placeholder="t('views.find_job')" :aria-label="t('views.find_job')">
      </label>
      <div class="list">
        <div v-for="id in chosen" :key="id" class="exp-row">
          <span class="what">
            <router-link class="name" :to="{ name: 'table', params: { project, tableId: id } }" :title="tableOf(id)?.description || id">{{ nameOf(id) }}</router-link>
            <span v-if="tableOf(id)?.flow !== nameOf(id)" class="flow">{{ tableOf(id)?.flow }}</span>
          </span>
          <span class="data">
            <template v-if="empty.includes(id)">{{ t('views.no_data_here') }}</template>
            <template v-else-if="sourceOf(id)">{{ sourceOf(id)!.last_data_at ? t('views.data_ago', { ago: relativeTime(sourceOf(id)!.last_data_at!) }) : t('views.no_data') }}</template>
            <span v-if="sourceOf(id) && sourceOf(id)!.observation_state !== 'ok'" :title="t('views.unconfirmed_hint')"> · {{ t('views.obs_' + sourceOf(id)!.observation_state) }}</span>
          </span>
          <button type="button" class="act" :title="t('common.remove_item', { name: nameOf(id) })" :aria-label="t('common.remove_item', { name: nameOf(id) })" @click="emit('remove', id)"><v-icon size="16">mdi-close</v-icon></button>
          <div v-for="w in sourceOf(id)?.warnings ?? []" :key="w" class="warn-line">{{ w }}</div>
        </div>
        <template v-if="others.length">
          <div class="group">{{ t('views.tables_other') }}</div>
          <div v-for="x in others" :key="x.id" class="exp-row other">
            <span class="what"><span class="name">{{ x.name }}</span><span v-if="x.flow !== x.name" class="flow">{{ x.flow }}</span></span>
            <span />
            <button type="button" class="act" :title="t('views.add_job')" :aria-label="`${t('views.add_job')}: ${x.name}`" @click="emit('add', x.id)"><v-icon size="16">mdi-plus</v-icon></button>
          </div>
        </template>
        <div v-if="!chosen.length && !others.length" class="none">{{ t('views.no_job_match') }}</div>
      </div>
    </v-card>
  </v-dialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { relativeTime } from '@/utils/relativeTime'
import type { ExperimentView } from '@/types/api'
import type { ViewSource } from '@/types/views'

const props = defineProps<{
  project: string
  selected: string[]
  /** the project's tables */
  tables: ExperimentView[]
  sources?: ViewSource[]
  /** chosen tables with no data in this view */
  empty: string[]
}>()
const emit = defineEmits<{ add: [id: string]; remove: [id: string] }>()
const { t } = useI18n()

const open = ref(false)
const tableOf = (id: string) => props.tables.find((x) => x.id === id)
const sourceOf = (id: string) => props.sources?.find((s) => s.job_id === id)
const nameOf = (id: string) => tableOf(id)?.name || sourceOf(id)?.note || id
const warned = computed(() => props.selected.filter((id) => (sourceOf(id)?.warnings ?? []).length).length)

const filter = ref('')
const matches = (text: string) => filter.value.toLowerCase().split(/\s+/).every((w) => text.toLowerCase().includes(w))
// tables with data first, the rest after
const chosen = computed(() => props.selected.filter((id) => matches(`${id} ${nameOf(id)} ${tableOf(id)?.flow ?? ''}`))
  .sort((a, b) => Number(props.empty.includes(a)) - Number(props.empty.includes(b))))
const others = computed(() => props.tables.filter((x) => !props.selected.includes(x.id) && matches(`${x.id} ${x.name} ${x.flow}`)))
</script>

<style scoped>
.tables-tag {
  display: inline-flex; align-items: center; gap: 6px; height: 24px; padding: 0 9px; border: 1px solid rgb(var(--v-theme-outline-variant)); border-radius: var(--radius);
  background: rgb(var(--v-theme-surface)); cursor: pointer; font: inherit; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface));
}
.tables-tag:hover { border-color: rgb(var(--v-theme-on-surface), 0.4); }
.tables-tag.warn { border-color: rgb(var(--v-theme-warning)); }
.part { color: rgb(var(--v-theme-on-surface-variant)); }
.part::before { content: '· '; }
.tables { padding: 16px 20px 12px; font-size: var(--fs-base); }
.head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 8px; }
.head h2 { margin: 0; font-size: var(--fs-heading); font-weight: 500; }
.find {
  display: flex; align-items: center; gap: 8px; height: 34px; padding: 0 10px; margin-bottom: 8px; border: 1px solid rgb(var(--v-theme-outline-variant)); border-radius: var(--radius);
  color: rgb(var(--v-theme-on-surface-variant));
}
.find:focus-within { border-color: rgb(var(--v-theme-primary)); }
.find input { flex: 1; min-width: 0; border: none; outline: none; background: none; font: inherit; color: rgb(var(--v-theme-on-surface)); }
.list { overflow-y: auto; }
.exp-row {
  display: grid; grid-template-columns: minmax(0, 1fr) auto 28px; align-items: center; column-gap: 14px; min-height: 40px; padding: 5px 0;
  border-top: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
}
.exp-row:first-child { border-top: none; }
.what { display: flex; flex-direction: column; min-width: 0; }
.name { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; color: inherit; text-decoration: none; }
a.name:hover { text-decoration: underline; text-underline-offset: 2px; }
.flow, .data, .group { font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.flow { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.data { white-space: nowrap; }
.group { padding: 14px 0 6px; }
.warn-line { grid-column: 1 / -1; font-size: var(--fs-meta); color: rgb(var(--v-theme-warning)); }
.act { display: inline-flex; align-items: center; justify-content: center; width: 28px; height: 28px; border: none; border-radius: var(--radius); background: none; cursor: pointer; color: rgb(var(--v-theme-on-surface-variant)); }
.act:hover { background: rgb(var(--v-theme-on-surface), 0.06); color: rgb(var(--v-theme-on-surface)); }
.none { padding: 20px 0; text-align: center; color: rgb(var(--v-theme-on-surface-variant)); }
</style>
