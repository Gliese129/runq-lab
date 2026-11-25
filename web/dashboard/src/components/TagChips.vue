<template>
  <!-- An experiment's or a view's tags after its name: small neutral
       labels (never a status colour). Set from the job / view file or
       `runq tag`; the dashboard only shows them. -->
  <span v-if="tags?.length" class="tag-chips">
    <span v-for="tg in tags" :key="tg" class="tag-chip" :class="{ on: active?.includes(tg) }">{{ tg }}</span>
  </span>
</template>

<script setup lang="ts">
defineProps<{
  tags?: string[]
  /** tags the page filters by: drawn a little stronger */
  active?: string[]
}>()
</script>

<style scoped>
.tag-chips { display: inline-flex; flex-wrap: wrap; align-items: center; gap: 4px; vertical-align: middle; }
.tag-chip {
  font-size: var(--fs-micro); font-weight: 400; line-height: 16px; padding: 0 6px; border-radius: var(--radius-sm);
  white-space: nowrap; color: rgb(var(--v-theme-on-surface-variant));
  background: rgb(var(--v-theme-on-surface), 0.05);
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
}
.tag-chip.on { color: rgb(var(--v-theme-on-surface)); border-color: rgb(var(--v-theme-on-surface), 0.35); }
</style>
