<template>
  <!-- Cancelling a flow run whose runs another one needs too: say which, and
       let the researcher pick. -->
  <v-dialog :model-value="modelValue" max-width="480" @update:model-value="(v: boolean) => emit('update:modelValue', v)">
    <v-card>
      <v-card-title class="text-subtitle-1 title">{{ t('confirm.kill_graph_title', { flow, seq }) }}</v-card-title>
      <v-card-text class="text-body-2">
        <div>{{ t('kill.shared', { n: shared.length }) }}</div>
        <ul class="shared">
          <li v-for="r in shared.slice(0, SHOWN)" :key="r.id">
            <StatusGlyph :status="r.status" still />
            <span class="what" :title="r.id">{{ r.step }}{{ r.cell ? ` #${r.cell}` : '' }}</span>
            <span class="by">
              <router-link v-for="f in r.shared_with" :key="f.id" :to="{ name: 'flow-run', params: { project, flowRunId: f.id } }">{{ f.flow }} #{{ f.seq }}</router-link>
            </span>
          </li>
          <li v-if="shared.length > SHOWN" class="faint">{{ t('kill.more', { n: shared.length - SHOWN }) }}</li>
        </ul>
        <v-radio-group v-model="choice" hide-details density="compact">
          <v-radio v-if="own" value="keep" :label="t('kill.keep', { n: own })" />
          <v-radio value="stop" :label="t('kill.stop', { n: runs.length })" />
        </v-radio-group>
      </v-card-text>
      <v-card-actions>
        <v-spacer />
        <v-btn variant="text" size="small" @click="emit('update:modelValue', false)">{{ t('confirm.kill_graph_keep') }}</v-btn>
        <v-btn color="error" variant="tonal" size="small" @click="emit('kill', choice === 'stop')">
          {{ t('confirm.kill_graph_do', { n: choice === 'stop' ? runs.length : own }) }}
        </v-btn>
      </v-card-actions>
    </v-card>
  </v-dialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import StatusGlyph from '@/components/StatusGlyph.vue'
import type { RunView } from '@/types/api'

const SHOWN = 6
/** runs: the ones still going */
const props = defineProps<{ modelValue: boolean; flow: string; seq: number; project: string; runs: RunView[] }>()
const emit = defineEmits<{ 'update:modelValue': [boolean]; kill: [shared: boolean] }>()
const { t } = useI18n()

const shared = computed(() => props.runs.filter((r) => r.shared_with?.length))
const own = computed(() => props.runs.length - shared.value.length)
const choice = ref<'keep' | 'stop'>('keep')
// With nothing but shared runs going, stopping them is all there is to pick.
watch([() => props.modelValue, own], ([open], was) => {
  if (open && !was?.[0]) choice.value = own.value ? 'keep' : 'stop'
  else if (!own.value) choice.value = 'stop'
}, { immediate: true })
</script>

<style scoped>
.title { white-space: normal; }
.shared { list-style: none; margin: 8px 0 12px; padding: 0; }
.shared li { display: flex; align-items: center; gap: 8px; padding: 3px 0; min-width: 0; }
.what { flex: none; max-width: 45%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.by { display: flex; gap: 8px; min-width: 0; overflow: hidden; }
.by a { color: rgb(var(--v-theme-on-surface-variant)); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
