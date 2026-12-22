<template>
  <!-- A value and its error, under the others of its column (alignNumbers). -->
  <span class="num"><i v-if="num.lead" :style="{ width: num.lead + 'ch' }" /><span :class="mainClass">{{ num.main }}</span><span v-if="!plain && (num.err || num.errGap)" class="num-err">{{ num.err ? ' ' : '' }}<i :style="{ width: num.errGap + (num.err ? 0 : 1) + 'ch' }" />{{ num.err }}</span></span>
</template>

<script setup lang="ts">
import type { NumText } from '@/utils/numText'

defineProps<{ num: NumText; mainClass?: string; /** the value without its error */ plain?: boolean }>()
</script>

<style scoped>
.num { white-space: pre; }
.num i { display: inline-block; }
.num-err { font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
</style>
