<template>
  <!-- What a table's rows are grouped by, outermost first. Drag a key (or
       ← → on it) to change the order. -->
  <div class="group-bar" role="group" :aria-label="t('results.group_by')">
    <span class="lab">{{ t('results.group_by') }}</span>
    <template v-for="(k, i) in layout.order.value" :key="k">
      <v-icon v-if="i" size="14" class="sep">mdi-chevron-right</v-icon>
      <button
        type="button" class="key" :class="[layout.dropClass(k), { moving: layout.dragged.value === k }]" :data-key="k" :title="t('results.drag_group')"
        @pointerdown="layout.dragKey(k, $event)"
        @keydown.left.prevent="layout.nudge(k, -1)" @keydown.right.prevent="layout.nudge(k, 1)"
      ><v-icon size="14" class="grip">mdi-drag-vertical</v-icon>{{ label(k) }}</button>
    </template>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { useTableLayout } from '@/composables/useTableLayout'

defineProps<{ layout: ReturnType<typeof useTableLayout>; label: (key: string) => string }>()
const { t } = useI18n()
</script>

<style scoped>
.group-bar { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; min-width: 0; font-size: var(--fs-meta); }
.lab { margin-right: 4px; color: rgb(var(--v-theme-on-surface-variant)); }
.sep { color: rgb(var(--v-theme-on-surface-variant)); opacity: 0.6; }
.key {
  display: inline-flex; align-items: center; gap: 2px; height: 26px; padding: 0 9px 0 3px; border: 1px solid rgb(var(--v-theme-outline-variant)); border-radius: var(--radius);
  background: rgb(var(--v-theme-surface)); color: rgb(var(--v-theme-on-surface)); cursor: grab; touch-action: none; user-select: none; font: inherit; font-size: var(--fs-meta); white-space: nowrap;
}
.key:hover { border-color: rgb(var(--v-theme-on-surface), 0.4); }
.key:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); outline-offset: 1px; }
.key.moving { opacity: 0.4; }
.key.drop-before { box-shadow: -3px 0 0 rgb(var(--v-theme-primary)); }
.key.drop-after { box-shadow: 3px 0 0 rgb(var(--v-theme-primary)); }
.grip { color: rgb(var(--v-theme-on-surface-variant)); opacity: 0.7; }
</style>
