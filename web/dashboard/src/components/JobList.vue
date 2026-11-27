<template>
  <div class="job-list row-list" role="list">
    <div
      v-for="j in jobs"
      :key="j.id"
      class="job-row row-list-row"
      :class="{
        'with-project': showProject,
        previewable,
        selected: j.id === selectedId || j.id === previewId,
        'flash-fail': flashingJobs.has(j.id),
      }"
      :draggable="draggable ? 'true' : undefined"
      @dragstart="draggable && onDragStart(j, $event)"
      :style="showProject ? { '--project': color(j.project) } : undefined"
      role="listitem"
      tabindex="0"
      :aria-label="t('a11y.open_job', { id: j.id.slice(0, 8) })"
      :title="[j.name, j.description].filter(Boolean).join('\n\n') || undefined"
      @click="emit('open', j)"
      @keydown.enter="emit('open', j)"
      @keydown.space.prevent="previewable && emit('preview', j)"
    >
      <code class="rl-id">{{ j.id.slice(0, 8) }}</code>
      <div class="job-text">
        <div class="job-name">
          <JobNote class="job-note" :note="j.name" :description="j.description" :common="common.get(j.project)" />
          <TagChips :tags="j.tags" :active="activeTags" />
        </div>
        <div v-if="phraseOf(j) || showProject" class="job-sub">
          <StatusPhraseText v-if="phraseOf(j)" class="phrase" :phrase="phraseOf(j)" />
          <span v-if="showProject">{{ j.project }}</span>
        </div>
      </div>
      <StatusDot class="job-status" :status="j.status" kind="job" :size="8" :still="isStale(j)" />
      <div class="job-progress rl-progress">
        <SegmentedProgress :counts="j.tasks" :height="3" style="width: 56px" />
        <Transition name="vflash"><span :key="`${j.tasks.completed}/${j.tasks.total}`">{{ j.tasks.completed }}/{{ j.tasks.total }}</span></Transition>
      </div>
      <span v-if="isStale(j)" class="rl-time stale" :title="t('fresh.stale_hint')">◷ {{ t('fresh.stopped_at', { time: relativeTime(j.refreshed_at ?? 0) }) }}</span>
      <span v-else class="rl-time">{{ relativeTime(lastActivity(j)) }}</span>
      <button
        v-if="previewable"
        type="button"
        class="preview-btn"
        :class="{ on: j.id === previewId }"
        :title="t('preview.toggle')"
        :aria-label="t('preview.toggle')"
        :aria-pressed="j.id === previewId"
        @click.stop="emit('preview', j)"
        @keydown.enter.stop="emit('preview', j)"
      >
        <v-icon size="15">mdi-dock-right</v-icon>
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { JobSummary } from '@/types/api'
import { lastActivity } from '@/utils/lastActivity'
import { useProjectColors } from '@/composables/useProjectColors'
import JobNote from './JobNote.vue'
import StatusPhraseText from './StatusPhraseText.vue'
import TagChips from './TagChips.vue'
import StatusDot from './StatusDot.vue'
import SegmentedProgress from './SegmentedProgress.vue'
import { relativeTime } from '@/utils/relativeTime'
import { isStale } from '@/utils/freshness'
import { flashingJobs } from '@/composables/useFailureWatch'
import { statusPhrase } from '@/utils/statusPhrase'

withDefaults(defineProps<{
  jobs: JobSummary[]
  /** Per-project words to show muted (see utils/noteTokens). */
  common?: Map<string, Set<string>>
  showProject?: boolean
  /** keyboard-focused row */
  selectedId?: string
  /** row currently shown in the right-hand preview drawer */
  previewId?: string
  /** show quick-preview button & Space shortcut */
  previewable?: boolean
  /** rows can be dragged onto a section */
  draggable?: boolean
  /** tags the page filters by (their chips are drawn stronger) */
  activeTags?: string[]
}>(), { common: () => new Map(), showProject: true, selectedId: '', previewId: '', previewable: false, draggable: false, activeTags: () => [] })
const emit = defineEmits<{ open: [job: JobSummary]; preview: [job: JobSummary] }>()
const { t } = useI18n()
const color = useProjectColors()
// the dot said in words (line two; compact density leaves it out)
const phraseOf = (j: JobSummary) => statusPhrase(j, t)

/** MIME type of a dragged job id (sections read it on drop). */
const JOB_DRAG_TYPE = 'application/x-runq-job'
function onDragStart(j: JobSummary, e: DragEvent) {
  e.dataTransfer?.setData(JOB_DRAG_TYPE, j.id)
  e.dataTransfer?.setData('text/plain', j.id)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}
</script>

<style scoped>
/* Box, grid and hover come from .row-list (main.css), shared with drafts
   and views. */
.job-row.previewable {
  grid-template-columns: 72px minmax(0, 1fr) 12px 92px minmax(64px, auto) 26px;
}
@media (max-width: 640px) {
  .job-row.previewable {
    grid-template-columns: minmax(0, 1fr) 12px 52px;
  }
  .preview-btn { display: none !important; }
}
/* Project colour as a bar on the row's left edge — read before the text,
   and kept apart from the status dot on the right. Only where projects mix:
   on a project's own page every bar would be the same colour, just noise. */
.job-row.with-project::before {
  content: '';
  position: absolute;
  left: 0; top: 0; bottom: 0;
  width: 4px;
  background: var(--project);
}
.job-row.selected { background: rgb(var(--v-theme-on-surface), 0.07); }
.job-row[draggable='true'] { cursor: grab; }
/* Two lines: the name, then what the dot means (each count in its state's
   colour). The description is the row's hover, not a line: it is long and
   the preview and the experiment page show it. Compact density keeps one
   line, the name. */
.job-row { padding-top: 6px; padding-bottom: 6px; }
.job-text { min-width: 0; white-space: nowrap; overflow: hidden; }
.job-name { display: flex; align-items: center; gap: 8px; min-width: 0; }
.job-note { display: block; min-width: 0; font-size: var(--row-fs); overflow: hidden; text-overflow: ellipsis; }
.job-name > .tag-chips { flex: none; flex-wrap: nowrap; }
.job-sub {
  margin-top: 1px; font-size: var(--fs-meta);
  color: rgb(var(--v-theme-on-surface-variant));
  min-width: 0; overflow: hidden; text-overflow: ellipsis;
}
.job-sub > span + span::before { content: ' · '; color: rgb(var(--v-theme-on-surface-variant)); }
.appearance-density-compact .job-row { padding-top: 0; padding-bottom: 0; }
.appearance-density-compact .job-text { display: flex; align-items: baseline; gap: 8px; }
.appearance-density-compact .job-name { flex: none; max-width: 70%; }
.appearance-density-compact .job-sub { margin-top: 0; }
.appearance-density-compact .phrase { display: none; }
.appearance-density-compact .phrase + span::before { content: none; }
.job-progress { display: flex; align-items: center; gap: 8px; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.preview-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  border-radius: var(--radius-sm);
  background: none;
  border: none;
  cursor: pointer;
  color: rgb(var(--v-theme-on-surface-variant));
  opacity: 0;
  transition: opacity var(--dur-fast) ease, background-color var(--dur-fast) ease;
}
.job-row:hover .preview-btn,
.job-row:focus-within .preview-btn,
.preview-btn.on {
  opacity: 1;
}
.preview-btn:hover {
  background: rgb(var(--v-theme-on-surface), 0.08);
  color: rgb(var(--v-theme-on-surface));
}
.preview-btn.on {
  color: rgb(var(--v-theme-primary));
  background: rgb(var(--v-theme-primary), 0.12);
}
</style>
