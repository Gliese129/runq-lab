<template>
  <!-- What the run is and how it was started: its params, the command with
       every upstream written as its directory, what it read, and where the
       scheduler put it. -->
  <div class="params-tab">
    <RunParamsList v-if="run.params && Object.keys(run.params).length" :params="run.params" :use="run.param_use" :swept="varying" />

    <section v-if="run.command">
      <div class="head"><span>{{ t('task.exec_command') }}</span><button type="button" class="link" @click="copy(run.command)">{{ t('task.copy') }}</button></div>
      <pre class="command">{{ run.command }}</pre>
    </section>

    <section v-if="inputs.length">
      <div class="head"><span>{{ t('run.read') }}</span></div>
      <div v-for="i in inputs" :key="i.kind + (i.upstream || i.path)" class="input">
        <template v-if="i.upstream">
          <router-link :to="runRoute(i.upstream)">{{ nameOf(i.upstream) }}</router-link>
          <code>{{ i.upstream }}</code>
          <span v-if="i.kind === 'wait'" class="faint">{{ t('run.only_waits') }}</span>
        </template>
        <code class="path" :title="i.path || i.task_dir"><bdi>{{ i.path || i.task_dir }}</bdi></code>
      </div>
    </section>

    <dl class="facts">
      <template v-for="[k, v] in facts" :key="k"><dt>{{ k }}</dt><dd :title="v">{{ v }}</dd></template>
    </dl>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import RunParamsList from '@/components/RunParamsList.vue'
import { useRunInputsQuery } from '@/queries/useRunQueries'
import { useSnackbar } from '@/composables/useSnackbar'
import { formatDuration } from '@/utils/relativeTime'
import type { RunView } from '@/types/api'

const props = defineProps<{
  run: RunView
  project: string
  flowRunId: string
  /** every run on the page, to name an upstream by its step */
  known: RunView[]
  /** the params its step's runs differ in */
  varying: Set<string>
}>()
const { t, te } = useI18n()
const snack = useSnackbar()

const inputsQuery = useRunInputsQuery(() => props.run.id, () => true)
const inputs = computed(() => inputsQuery.data.value ?? [])
const find = (id: string) => props.known.find((r) => r.id === id)
function nameOf(id: string) {
  const r = find(id)
  return r ? [r.step, r.cell ? `#${r.cell}` : ''].filter(Boolean).join(' ') : id
}
const runRoute = (id: string) => ({
  name: 'flow-run', params: { project: props.project, flowRunId: find(id)?.role ? props.flowRunId : find(id)?.flow_run_id ?? props.flowRunId, runId: id },
})

const facts = computed(() => {
  const r = props.run
  const out: [string, string][] = []
  const add = (k: string, v?: string | number | null) => { if (v !== undefined && v !== null && v !== '') out.push([t(k), String(v)]) }
  const time = (s?: number, est?: boolean) => (s == null ? undefined : `${est ? '≈' : ''}${formatDuration(s)}`)
  add('run.sched_job', r.external_id)
  add('run.sched_name', r.sched_name)
  const state = r.native_state && te(`native.${r.native_state}`) ? t(`native.${r.native_state}`) : r.native_state
  add('run.sched_state', [state, r.queue].filter(Boolean).join(' · '))
  if ((r.shard_count ?? 1) > 1) add('run.shard', `${(r.shard_index ?? 0) + 1} / ${r.shard_count}`)
  add('task.gpus', r.gpus)
  add('job.queue_seconds', time(r.queue_seconds, r.queue_estimated))
  add('job.elapsed', time(r.elapsed_seconds, r.time_estimated))
  add('run.exit_code', r.exit_code)
  add('task.exec_working_dir', r.working_dir)
  add('task.exec_task_dir', r.task_dir)
  add('run.log_path', r.log_path)
  return out
})

async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    snack.success(t('common.copied'))
  } catch { snack.error(t('common.error')) }
}
</script>

<style scoped>
.params-tab { display: flex; flex-direction: column; gap: 16px; }
.head { display: flex; justify-content: space-between; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); margin-bottom: 4px; }
.link { border: none; background: none; padding: 0; cursor: pointer; font: inherit; color: inherit; }
.link:hover { color: rgb(var(--v-theme-on-surface)); }
.command {
  margin: 0; padding: 10px 12px; border-radius: var(--radius); background: rgb(var(--v-theme-on-surface), 0.04);
  font-family: var(--font-mono); font-size: var(--fs-micro); line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere;
}
.input { display: flex; align-items: baseline; gap: 10px; font-size: var(--fs-meta); line-height: 1.8; min-width: 0; }
.input a { color: inherit; text-underline-offset: 2px; white-space: nowrap; }
.input code { background: none; padding: 0; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); white-space: nowrap; }
.input .path { min-width: 0; overflow: hidden; text-overflow: ellipsis; direction: rtl; text-align: left; }
.faint { color: rgb(var(--v-theme-on-surface-variant)); white-space: nowrap; }
.facts { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 2px 20px; margin: 0; font-size: var(--fs-meta); }
.facts dt { color: rgb(var(--v-theme-on-surface-variant)); }
.facts dd { margin: 0; font-family: var(--font-mono); font-size: var(--fs-micro); line-height: 21px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
