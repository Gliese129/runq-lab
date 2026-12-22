<template>
  <!-- A column's right edge in its header: drag to size the column, double
       click to let the table size itself. The th holds it (position). -->
  <span class="col-grip" :title="t('results.grip')" @pointerdown="(e) => emit('start', e)" @click.stop @dblclick.stop="emit('auto')" />
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'

const emit = defineEmits<{ start: [e: PointerEvent]; auto: [] }>()
const { t } = useI18n()
</script>

<style scoped>
.col-grip { position: absolute; top: 0; right: 0; bottom: 0; width: 9px; cursor: col-resize; touch-action: none; user-select: none; }
.col-grip::after { content: ''; position: absolute; top: 20%; bottom: 20%; right: 0; width: 2px; border-radius: 1px; background: rgb(var(--v-theme-outline-variant)); opacity: 0; }
:global(thead:hover .col-grip::after) { opacity: 1; }
.col-grip:hover::after, .col-grip:active::after { opacity: 1; top: 0; bottom: 0; background: rgb(var(--v-theme-primary)); }
</style>
