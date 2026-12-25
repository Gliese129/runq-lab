<template>
  <!-- One run: its state in a line, then its log, curves, files, and params
       and command. A failed one can run again. -->
  <section class="run-panel">
    <div class="line">
      <StatusGlyph :status="status" :still="run.stale" />
      <span v-if="title" class="title">{{ title }}</span>
      <span class="state" :style="{ color: statusStyle('task', status).css }">{{ stateText }}</span>
      <button type="button" class="id" :title="t('common.copy')" @click="copy(run.id)">{{ run.id }}</button>
      <button v-if="run.external_id" type="button" class="id" :title="run.sched_name || t('run.sched_job')" @click="copy(run.external_id)">
        {{ t('run.job_n', { n: run.external_id }) }}
      </button>
      <a v-for="l in links" :key="l.name" class="ext" :href="l.url" target="_blank" rel="noopener">{{ l.label }} ↗</a>
      <v-spacer />
      <button v-if="run.status === 'failed' || run.status === 'killed'" type="button" class="ghost-btn" :disabled="busy" @click="emit('rerun', run)">{{ t('run.rerun') }}</button>
    </div>

    <!-- Why it never ran, verbatim: the submission failed, an upstream run
         did, or runq holds it. The log has nothing then. -->
    <pre v-if="reason.length" class="evidence" :class="run.waiting ? 'waiting' : run.status"><template v-for="(p, i) in reason" :key="i"><router-link v-if="p.run" :to="{ name: 'flow-run', params: { project, flowRunId: p.run.flow_run_id ?? flowRunId, runId: p.run.id } }">{{ p.text }}</router-link><template v-else>{{ p.text }}</template></template></pre>

    <nav class="tabs" role="tablist">
      <button
        v-for="k in TABS" :key="k" type="button" role="tab" class="tab" :class="{ on: tab === k }"
        :aria-selected="tab === k" @click="emit('update:tab', k)"
      >{{ t('run.tab_' + k) }}</button>
    </nav>

    <RunLog v-if="tab === 'log'" :key="run.id" :run="run" :flow-run-id="flowRunId" />
    <template v-else-if="tab === 'curves'">
      <RunCurves v-if="Object.keys(run.metrics ?? {}).length" :key="run.id" :run-id="run.id" :active="isActiveRun(run)" :metrics="run.metrics!" :project="project" />
      <div v-else class="quiet">{{ t('task.no_metrics') }}</div>
    </template>
    <FileTree v-else-if="tab === 'files'" :key="run.id" :dir="run.task_dir" :target="run.target ?? ''" />
    <RunParams v-else :key="run.id" :run="run" :project="project" :flow-run-id="flowRunId" :known="known" :varying="varying" />
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import StatusGlyph from '@/components/StatusGlyph.vue'
import { statusStyle } from '@/components/statusGrammar'
import FileTree from '@/components/FileTree.vue'
import { useCancelling } from '@/composables/useCancelling'
import { useSnackbar } from '@/composables/useSnackbar'
import { isActiveRun } from '@/queries/useRunQueries'
import { linkRuns, runSeconds } from '@/utils/flowGraph'
import { formatDuration, relativeTime } from '@/utils/relativeTime'
import type { RunView } from '@/types/api'
import RunCurves from './RunCurves.vue'
import RunLog from './RunLog.vue'
import RunParams from './RunParams.vue'
import { TABS, type RunTab } from './runTabs'

const props = defineProps<{
  run: RunView
  /** the step's name, when no list above already says which run this is */
  title?: string
  tab: RunTab
  project: string
  flowRunId: string
  known: RunView[]
  varying: Set<string>
  /** a rerun draft is being made */
  busy?: boolean
}>()
const emit = defineEmits<{ 'update:tab': [tab: RunTab]; rerun: [run: RunView] }>()
const { t } = useI18n()
const snack = useSnackbar()
const { displayStatus } = useCancelling()

const status = computed(() => displayStatus(props.run))
const now = ref(Date.now() / 1000)
const tick = window.setInterval(() => { now.value = Date.now() / 1000 }, 10_000)
onBeforeUnmount(() => window.clearInterval(tick))
const stateText = computed(() => {
  const r = props.run
  const word = t(r.status === 'pending' && r.waiting ? 'status.task.waiting' : 'status.task.' + status.value)
  const sec = runSeconds(r, now.value)
  return [
    word,
    r.status_source === 'inferred' ? t('run.inferred') : '',
    r.provisional ? t('run.provisional') : '',
    sec == null ? '' : formatDuration(sec),
    r.status === 'running' && r.current_step != null ? `step ${r.current_step}` : '',
    r.finished_at ? relativeTime(r.finished_at) : '',
  ].filter(Boolean).join(' · ')
})
const reason = computed(() => linkRuns(props.run.failure_detail ?? '', props.known, props.run.id))
const links = computed(() => Object.entries(props.run.links ?? {}).map(([name, url]) => ({ name, url, label: name === 'wandb' ? 'W&B' : name })))

async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    snack.success(t('common.copied'))
  } catch { snack.error(t('common.error')) }
}
</script>

<style scoped>
.run-panel { display: flex; flex-direction: column; gap: 10px; min-width: 0; }
.line { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 12px; }
.title { font-size: var(--fs-heading); font-weight: 500; }
.state { font-size: var(--fs-meta); }
.id {
  border: none; background: none; padding: 0; cursor: pointer; font-family: var(--font-mono); font-size: var(--fs-micro);
  color: rgb(var(--v-theme-on-surface-variant));
}
.id:hover { color: rgb(var(--v-theme-on-surface)); }
.ext { font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); text-decoration: none; }
.ext:hover { color: rgb(var(--v-theme-on-surface)); }
.evidence {
  margin: 0; padding: 10px 12px; max-height: 260px; overflow: auto; border-radius: var(--radius);
  border-left: 3px solid rgb(var(--v-theme-warning)); background: rgb(var(--v-theme-warning), 0.07);
  font-family: var(--font-mono); font-size: var(--fs-micro); line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere;
}
.evidence.failed { border-left-color: rgb(var(--v-theme-error)); background: rgb(var(--v-theme-error), 0.06); }
.evidence.waiting { border-left-color: rgb(var(--v-theme-neutral)); background: rgb(var(--v-theme-on-surface), 0.03); }
.evidence a { color: inherit; text-underline-offset: 3px; }
.quiet { padding: 24px 0; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
</style>
