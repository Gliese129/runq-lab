<template>
  <!-- What needs me, what is running, across projects; a study is browsed
       on its project page. -->
  <div class="overview" :class="{ wide }">
    <v-skeleton-loader v-if="query.isLoading.value" type="list-item-two-line@6" />
    <div v-else-if="query.isError.value && !runs.length" class="nothing">
      <div>{{ t('ov.load_failed') }}</div>
      <button type="button" class="ghost-btn" @click="query.refetch()">{{ t('common.retry') }}</button>
    </div>
    <div v-else-if="!runs.length" class="nothing">
      <ChibiMascot :size="64" mood="happy" />
      <div>{{ t('ov.empty') }}</div>
      <code>runq draft flow.yaml</code>
    </div>

    <template v-else>
      <div class="col">
        <section v-if="model.attention.length" class="block">
          <h2>{{ t('ov.attention') }}</h2>
          <div v-for="a in shownAttention" :key="a.kind === 'failed' ? a.run.id : a.target" class="att">
            <template v-if="a.kind === 'failed'">
              <StatusDot :status="a.run.status" kind="job" :size="12" />
              <router-link class="att-text" :to="graphOf(a.run)">
                <div class="t1">{{ a.run.flow }} <span class="faint">#{{ a.run.seq }} · {{ a.run.project }}</span></div>
                <div class="t2"><StatusPhraseText :phrase="statusPhrase(a.run.runs, t)" /><span class="faint"> · {{ relativeTime(a.run.finished_at ?? 0) }}</span></div>
              </router-link>
              <button type="button" class="dismiss" :title="t('ov.dismiss')" :aria-label="t('ov.dismiss')" @click="markSeen(a.run.id, a.run.finished_at)"><v-icon size="14">mdi-close</v-icon></button>
            </template>
            <template v-else>
              <span class="faint" aria-hidden="true">◷</span>
              <router-link class="att-text t1" :to="{ name: 'targets' }">{{ `${a.target} · ${staleText(t, a.since, relativeTime)}` }}</router-link>
            </template>
          </div>
          <div v-if="hidden.length" class="more">
            <button type="button" class="link" @click="showAll = true">{{ t('ov.more_failed', { n: hidden.length }) }}</button>
            <button type="button" class="link" @click="dismissAll">{{ t('ov.dismiss_all') }}</button>
          </div>
        </section>

        <!-- One card per live flow run, the whole dependency drawn in it -->
        <section class="block">
          <h2>{{ t('ov.running') }}</h2>
          <div v-if="!model.running.length" class="quiet">{{ t('ov.nothing_running') }}</div>
          <router-link v-for="f in model.running" :key="f.id" class="run" :to="graphOf(f)">
            <div class="run-head">
              <ProjectDot :project="f.project" :size="8" />
              <span class="t1 strong">{{ f.flow }}</span><span class="faint small">{{ f.project }} · #{{ f.seq }}</span>
              <span class="faint small when">{{ isStale(f) ? `◷ ${staleText(t, f.refreshed_at, relativeTime)}` : relativeTime(f.created_at) }}</span>
            </div>
            <FlowRunFigure :run="f" />
            <div class="run-foot"><StatusPhraseText :phrase="statusPhrase(f.runs, t, waitingIn(f.steps))" /><span v-if="since(f)" class="faint">{{ since(f) }}</span></div>
          </router-link>
        </section>
      </div>

      <div class="col">
        <section class="block">
          <h2>{{ t('ov.projects') }}</h2>
          <div class="tiles">
            <router-link v-for="p in model.projects" :key="p.name" class="tile" :to="{ name: 'project', params: { project: p.name } }">
              <div class="tile-name"><ProjectDot :project="p.name" :size="8" /><span>{{ p.name }}</span></div>
              <div class="tile-blocks" aria-hidden="true"><span v-for="f in p.flows" :key="f.id" :style="blockStyle('job', f.status)" /></div>
              <div class="small tile-counts">
                <span v-if="p.running" :style="{ color: css('running') }">{{ t('ov.tile_running', { n: p.running }) }}</span>
                <span v-if="p.queued" class="faint">{{ t('ov.tile_queued', { n: p.queued }) }}</span>
                <span v-if="p.failed" :style="{ color: css('failed') }">{{ t('ov.tile_failed', { n: p.failed }) }}</span>
                <span class="faint when">{{ relativeTime(p.last) }}</span>
              </div>
            </router-link>
          </div>
        </section>

        <section v-if="model.recent.length" class="block">
          <h2>{{ t('ov.recent') }}</h2>
          <router-link v-for="f in model.recent" :key="f.id" class="rec" :to="graphOf(f)">
            <StatusDot :status="f.status" kind="job" :size="12" />
            <span class="t1">{{ f.flow }} <span class="faint">#{{ f.seq }} · {{ f.project }}</span></span>
            <span class="faint small">{{ f.status === 'killed' ? `${t('status.job.killed')} · ` : '' }}{{ relativeTime(f.finished_at ?? 0) }}</span>
          </router-link>
        </section>

        <!-- The way back once a project is archived -->
        <button type="button" class="link" :aria-expanded="archivedOpen" @click="archivedOpen = !archivedOpen">
          {{ t('archive.projects_history') }}<v-icon size="14">{{ archivedOpen ? 'mdi-chevron-up' : 'mdi-chevron-down' }}</v-icon>
        </button>
        <template v-if="archivedOpen">
          <div v-for="p in projectStore.archived" :key="p.name" class="archived">
            <ProjectDot :project="p.name" />
            <router-link :to="{ name: 'project', params: { project: p.name } }">{{ p.name }}</router-link>
            <button type="button" class="link" @click="unarchiveProject(p.name)">{{ t('archive.unarchive') }}</button>
          </div>
          <v-pagination
            v-if="projectStore.archivedTotal > 25" :model-value="projectStore.archivedPage" :length="Math.ceil(projectStore.archivedTotal / 25)"
            density="compact" @update:model-value="projectStore.loadArchived"
          />
        </template>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useDisplay } from 'vuetify'
import { useProjectStore } from '@/stores/projects'
import { useFlowRunsQuery } from '@/queries/useFlowRunQueries'
import { useSnackbar } from '@/composables/useSnackbar'
import { useSeenFailures } from '@/composables/useSeenFailures'
import ChibiMascot from '@/components/ChibiMascot.vue'
import FlowRunFigure from '@/components/FlowRunFigure.vue'
import ProjectDot from '@/components/ProjectDot.vue'
import StatusDot from '@/components/StatusDot.vue'
import StatusPhraseText from '@/components/StatusPhraseText.vue'
import { blockStyle, statusStyle } from '@/components/statusGrammar'
import { isStale, staleText } from '@/utils/freshness'
import { relativeTime, shortDuration } from '@/utils/relativeTime'
import { statusPhrase, waitingIn } from '@/utils/statusPhrase'
import { buildOverview, type Attention } from '@/utils/overviewModel'
import type { FlowRunSummary } from '@/types/api'

const { t } = useI18n()
const projectStore = useProjectStore()
const snack = useSnackbar()
const { seen, markSeen } = useSeenFailures()
const query = useFlowRunsQuery()
const runs = computed(() => query.data.value ?? [])
onMounted(() => { projectStore.fetch() })

// "Recently" moves with the clock, not only with new data.
const now = ref(Math.floor(Date.now() / 1000))
const tick = window.setInterval(() => { now.value = Math.floor(Date.now() / 1000) }, 30_000)
onBeforeUnmount(() => window.clearInterval(tick))

const model = computed(() => buildOverview(runs.value, seen.value, now.value))
// A long run of failures shows its newest few; the rest wait behind one
// click (or are all marked seen at once).
const FAILURES_SHOWN = 3
const showAll = ref(false)
const failures = computed(() => model.value.attention.filter((a): a is Extract<Attention, { kind: 'failed' }> => a.kind === 'failed'))
const hidden = computed<Attention[]>(() => (showAll.value ? [] : failures.value.slice(FAILURES_SHOWN)))
const shownAttention = computed(() => model.value.attention.filter((a) => !hidden.value.includes(a)))
function dismissAll() { for (const a of failures.value) markSeen(a.run.id, a.run.finished_at) }

const css = (s: string) => statusStyle('job', s).css
const graphOf = (f: FlowRunSummary) => ({ name: 'flow-run', params: { project: f.project, flowRunId: f.id } })
/** How long its longest-running run has been at it. */
function since(f: FlowRunSummary): string {
  const at = Math.min(...(f.steps ?? []).map((s) => s.running_since ?? Infinity))
  return Number.isFinite(at) ? shortDuration(Math.max(0, now.value - at)) : ''
}

const { width } = useDisplay()
const wide = computed(() => width.value >= 1280)

const archivedOpen = ref(false)
const oops = (e: any) => snack.error(e?.message || t('common.error'))
watch(archivedOpen, (open) => { if (open) projectStore.loadArchived().catch(oops) })
async function unarchiveProject(name: string) {
  try {
    await projectStore.unarchive(name)
    snack.undoable(t('archive.project_back'), () => { projectStore.archive(name).catch(oops) })
  } catch (e) { oops(e) }
}
</script>

<style scoped>
.overview.wide { display: grid; grid-template-columns: minmax(0, 2fr) minmax(0, 1fr); gap: 32px; align-items: start; }
.overview.wide > .nothing, .overview.wide > .v-skeleton-loader { grid-column: 1 / -1; }
.col { min-width: 0; }
.block { margin-bottom: 26px; }
h2 { margin: 0 0 8px; font-size: var(--fs-heading); font-weight: 500; }
a { color: inherit; text-decoration: none; }
.faint { color: rgb(var(--v-theme-on-surface-variant)); font-weight: 400; }
.small { font-size: var(--fs-meta); }
.quiet { font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.t1 { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.t2 { font-size: var(--fs-meta); overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.strong { font-weight: 500; }
.link { display: inline-flex; align-items: center; border: none; background: none; padding: 0; cursor: pointer; font-family: inherit; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.link:hover { color: rgb(var(--v-theme-on-surface)); }
.att {
  display: grid; grid-template-columns: 14px minmax(0, 1fr) 24px; align-items: center; gap: 12px; padding: 8px 8px 8px 14px; margin-bottom: 8px;
  border: 1px solid rgb(var(--v-theme-outline-variant)); border-radius: var(--radius-lg); background: rgb(var(--v-theme-surface));
}
.att-text { min-width: 0; }
.att:hover { border-color: rgb(var(--v-theme-on-surface), 0.3); }
.dismiss { display: inline-flex; align-items: center; justify-content: center; width: 24px; height: 24px; border: none; border-radius: var(--radius-sm); background: none; cursor: pointer; color: rgb(var(--v-theme-on-surface-variant)); }
.dismiss:hover { background: rgb(var(--v-theme-on-surface), 0.07); }
.more { display: flex; gap: 18px; padding: 2px; }
.run {
  display: flex; flex-direction: column; gap: 12px; padding: 14px 18px; margin-bottom: 12px;
  border: 1px solid rgb(var(--v-theme-outline-variant)); border-radius: var(--radius-lg); background: rgb(var(--v-theme-surface));
}
.run:hover, .tile:hover { border-color: rgb(var(--v-theme-on-surface), 0.3); }
.run:focus-visible, .tile:focus-visible, .rec:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); outline-offset: 1px; }
.run-head { display: flex; align-items: baseline; gap: 10px; min-width: 0; }
.run-head > :first-child { align-self: center; }
.when { margin-left: auto; white-space: nowrap; }
.run-foot { display: flex; gap: 12px; font-size: var(--fs-meta); }
.tiles { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 10px; }
.tile {
  display: flex; flex-direction: column; gap: 8px; min-width: 0; padding: 12px 14px;
  border: 1px solid rgb(var(--v-theme-outline-variant)); border-radius: var(--radius-lg); background: rgb(var(--v-theme-surface));
}
.tile-name { display: flex; align-items: center; gap: 8px; min-width: 0; }
.tile-name span:last-child { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tile-blocks { display: flex; flex-wrap: wrap; gap: 3px; min-height: 8px; }
.tile-blocks span { width: 14px; height: 8px; border-radius: 2px; box-sizing: border-box; }
.tile-counts { display: flex; gap: 10px; }
.rec { display: grid; grid-template-columns: 14px minmax(0, 1fr) auto; align-items: center; gap: 12px; min-height: var(--row-h); padding: 0 8px 0 4px; border-radius: var(--radius); }
.rec:hover { background: rgb(var(--v-theme-on-surface), 0.04); }
.archived { display: flex; align-items: center; gap: 10px; min-height: var(--row-h); padding: 0 8px; font-size: var(--fs-meta); }
.archived a { flex: 1; }
</style>
