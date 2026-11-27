<template>
  <!-- No results for this experiment yet: one line, and the call that
       writes them folded under it. Views of the project that do not read
       this experiment are not listed here. -->
  <div class="results-empty">
    <div class="line">
      <span>{{ t('results.none_title') }}</span>
      <span class="text-on-surface-variant"> · {{ t('results.none_body') }}</span>
    </div>
    <details class="mt-2">
      <summary class="text-caption text-on-surface-variant">{{ t('results.example') }}</summary>
      <div class="example mt-1">
        <code>{{ example.code }}</code>
        <v-btn size="x-small" variant="text" icon :aria-label="t('task.copy_detail')" @click="copy"><v-icon size="14">mdi-content-copy</v-icon></v-btn>
      </div>
    </details>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { useSnackbar } from '@/composables/useSnackbar'

defineProps<{ project: string }>()
const { t } = useI18n()
const snack = useSnackbar()

/** The call that writes a result row; generic, since no view of the
 *  project is known to read this experiment yet. */
const example = { code: 'runq.result({"acc": acc, "scored": n}, section="eval", split=split)' }

async function copy() {
  try {
    await navigator.clipboard.writeText(example.code)
    snack.success(t('common.copied'))
  } catch { /* clipboard blocked */ }
}
</script>

<style scoped>
.results-empty { padding: 12px 4px; max-width: 760px; }
.line { font-size: var(--fs-base); }
details > summary { cursor: pointer; }
.example code { font-family: var(--font-mono); font-size: var(--fs-meta); background: none; }
.example {
  display: flex; align-items: center; gap: 6px; padding: 8px 10px; border-radius: 8px;
  background: rgb(var(--v-theme-on-surface), 0.04); overflow-x: auto;
}
.example { align-items: flex-start; }
.example code { white-space: pre-wrap; overflow-wrap: anywhere; flex: 1; }
</style>
