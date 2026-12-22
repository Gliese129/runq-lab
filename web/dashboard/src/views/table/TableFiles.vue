<template>
  <!-- The files behind the table: each cell's run directory, opened one at
       a time (they can live in different flow runs). -->
  <div class="files">
    <nav class="cells" :aria-label="t('table.tab_cells')">
      <button v-for="c in cells" :key="c.run" type="button" class="cell" :class="{ on: c.run === open }" @click="open = c.run">
        <span class="n">#{{ c.ordinal }}</span><span class="what">{{ c.label }}</span>
      </button>
    </nav>
    <div class="tree">
      <FileTree v-if="run.data.value" :key="open" :dir="run.data.value.task_dir" :target="run.data.value.target ?? ''" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import FileTree from '@/components/FileTree.vue'
import { useRunQuery } from '@/queries/useRunQueries'

const props = defineProps<{ cells: { ordinal: number; run: string; label: string }[] }>()
const { t } = useI18n()
const open = ref(props.cells[0]?.run ?? '')
const run = useRunQuery(open)
</script>

<style scoped>
.files { display: grid; grid-template-columns: minmax(180px, 280px) minmax(0, 1fr); gap: 16px; align-items: start; }
.cells { max-height: 520px; overflow-y: auto; }
.cell {
  display: flex; gap: 10px; align-items: baseline; width: 100%; min-height: var(--row-h); padding: 6px 10px; border: none; border-radius: var(--radius);
  background: none; cursor: pointer; text-align: left; font-family: inherit; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface));
}
.cell:hover { background: rgb(var(--v-theme-on-surface), 0.03); }
.cell.on { background: rgb(var(--v-theme-on-surface), 0.06); }
.n { font-family: var(--font-mono); font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.what { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
@media (max-width: 720px) { .files { grid-template-columns: minmax(0, 1fr); } }
</style>
