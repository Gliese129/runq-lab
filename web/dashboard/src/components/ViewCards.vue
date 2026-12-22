<template>
  <!-- Saved views as cards (a table mark, a title of two lines at most, when
       it last changed): never mistaken for a flow's row. -->
  <div class="cards">
    <router-link
      v-for="v in views" :key="v.name" class="card" :to="{ name: 'view', params: { project: v.project, name: v.name } }"
      draggable="true" @dragstart="(e: DragEvent) => e.dataTransfer?.setData(VIEW_DRAG, v.name)"
    >
      <v-icon size="15" class="mark">mdi-table-eye</v-icon>
      <span class="title" :title="v.title || v.name">{{ v.title || v.name }}</span>
      <span class="foot"><TagChips :tags="v.tags" :active="activeTags" /><span class="when">{{ relativeTime(v.updated_at) }}</span></span>
    </router-link>
  </div>
</template>

<script setup lang="ts">
import TagChips from './TagChips.vue'
import { VIEW_DRAG } from '@/utils/drag'
import { relativeTime } from '@/utils/relativeTime'
import type { ViewSummary } from '@/types/views'

defineProps<{ views: ViewSummary[]; activeTags?: string[] }>()
</script>

<style scoped>
.cards { display: grid; grid-template-columns: repeat(auto-fill, minmax(230px, 1fr)); gap: 10px; }
.card {
  display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 6px 8px; align-content: space-between; min-height: 84px; padding: 12px 14px;
  border: 1px solid rgb(var(--v-theme-outline-variant)); border-radius: var(--radius-lg); text-decoration: none; color: rgb(var(--v-theme-on-surface));
}
.card:hover { border-color: rgb(var(--v-theme-on-surface), 0.35); }
.mark { margin-top: 3px; color: rgb(var(--v-theme-on-surface-variant)); }
.title { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; line-height: 1.4; }
.foot { grid-column: 1 / -1; display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.when { margin-left: auto; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); white-space: nowrap; }
</style>
