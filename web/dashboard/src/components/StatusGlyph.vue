<template>
  <!-- A state as its shape and colour (✓ ✕ ● ○ ■ ?); a live one breathes. -->
  <span class="glyph" :class="{ 'status-dot--pulse': live }" :style="{ color: style.css }" role="img" :aria-label="label">{{ STATUS_GLYPH[status] ?? '?' }}</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { STATUS_GLYPH, statusStyle } from './statusGrammar'

const props = withDefaults(defineProps<{ status: string; still?: boolean }>(), { still: false })
const { t } = useI18n()
const style = computed(() => statusStyle('task', props.status))
const live = computed(() => !!style.value.animated && !props.still)
const label = computed(() => t('status.task.' + props.status))
</script>

<style scoped>
.glyph { display: inline-block; flex: none; width: 1.1em; text-align: center; line-height: 1; }
</style>
