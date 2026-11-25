<template>
  <!-- An experiment's counts, each in its own state's colour; the
       separators stay neutral. -->
  <span v-if="phrase" class="status-phrase" :aria-label="phrase.text"><template v-for="(p, i) in phrase.parts" :key="i"><span v-if="i" class="sep" aria-hidden="true"> · </span><span :style="{ color: p.css }">{{ p.text }}</span></template></span>
</template>

<script setup lang="ts">
import type { StatusPhrase } from '@/utils/statusPhrase'

defineProps<{ phrase: StatusPhrase | null }>()
</script>

<style scoped>
.sep { color: rgb(var(--v-theme-on-surface-variant)); }
</style>
