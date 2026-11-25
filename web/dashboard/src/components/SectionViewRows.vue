<template>
  <!-- A section's views on its page, above its experiments: one row each —
       title, tags, last update — opening the view. -->
  <section class="section-views" :aria-label="t('views.title')">
    <div class="sv-head">{{ t('views.title') }} <span class="sv-n">{{ views.length }}</span></div>
    <div class="row-list" role="list">
      <router-link
        v-for="v in views" :key="v.name" class="sv-row" role="listitem"
        :to="{ name: 'view', params: { project: v.project, name: v.name } }" :title="`${v.title || v.name} (${v.name})`"
      >
        <v-icon size="15" class="sv-icon" aria-hidden="true">mdi-table-eye</v-icon>
        <span class="sv-title">{{ v.title || v.name }}</span>
        <TagChips :tags="v.tags" :active="activeTags" />
        <span class="sv-time">{{ relativeTime(v.updated_at) }}</span>
      </router-link>
    </div>
  </section>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { ViewSummary } from '@/types/views'
import { relativeTime } from '@/utils/relativeTime'
import TagChips from './TagChips.vue'

defineProps<{
  views: ViewSummary[]
  /** tags the page filters by (their chips are drawn stronger) */
  activeTags?: string[]
}>()
const { t } = useI18n()
</script>

<style scoped>
.section-views { margin-bottom: 16px; }
.sv-head { font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); padding: 0 4px 4px; }
.sv-n { font-variant-numeric: tabular-nums; opacity: 0.8; }
.sv-row {
  display: flex; align-items: center; gap: 10px; min-height: var(--row-h); padding: 0 14px;
  text-decoration: none; color: inherit;
  border-top: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
}
.sv-row:first-child { border-top: none; }
.sv-row:hover { background: rgb(var(--v-theme-on-surface), 0.03); }
.sv-row:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); outline-offset: -2px; }
.sv-icon { flex: none; color: rgb(var(--v-theme-on-surface-variant)); }
.sv-title { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--row-fs); }
.sv-row > .tag-chips { flex: none; flex-wrap: nowrap; }
.sv-time { margin-left: auto; flex: none; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
</style>
