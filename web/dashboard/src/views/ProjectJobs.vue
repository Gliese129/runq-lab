<template>
  <div class="project-page" :class="{ 'with-preview': showPreviewPane }">
    <div class="main-col" @dragstart="dragging = true" @dragend="dragging = false; dragOver = ''">
      <!-- Header: project identity + Experiments / Views primary switch + controls -->
      <div class="project-head">
        <div class="head-left">
          <ProjectDot :project="project" :size="12" />
          <div class="text-h6 font-weight-medium text-truncate">{{ project }}</div>

          <div class="mode-tabs" role="tablist">
            <button
              type="button"
              role="tab"
              class="mode-tab"
              :class="{ on: mode === 'experiments' }"
              :aria-selected="mode === 'experiments'"
              @click="setMode('experiments')"
            >
              <span>{{ t('project.tab_experiments') }}</span>
              <span class="mode-count">{{ taggedJobs.length }}</span>
            </button>
            <button
              type="button"
              role="tab"
              class="mode-tab"
              :class="{ on: mode === 'views' }"
              :aria-selected="mode === 'views'"
              @click="setMode('views')"
            >
              <span>{{ t('project.tab_views') }}</span>
              <span class="mode-count">{{ taggedViews.length }}</span>
            </button>
          </div>
        </div>

        <div class="head-right">
          <button
            v-if="mode === 'experiments' && sections.length"
            type="button"
            class="overview-toggle"
            :class="{ on: cardsOpen }"
            :aria-pressed="cardsOpen"
            @click="toggleCards"
          >
            <v-icon size="15">mdi-view-grid-outline</v-icon>
            <span>{{ t('project.section_overview') }}</span>
          </button>

          <v-btn
            variant="text"
            size="small"
            class="text-on-surface-variant"
            :title="projectArchived ? undefined : t('archive.project_tooltip')"
            @click="toggleProjectArchive"
          >
            <v-icon start size="16">{{ projectArchived ? 'mdi-archive-arrow-up-outline' : 'mdi-archive-arrow-down-outline' }}</v-icon>
            {{ projectArchived ? t('archive.unarchive') : t('archive.archive') }}
          </v-btn>
        </div>
      </div>

      <!-- Tags cut across sections (kind of run, benchmark): picking some
           keeps the experiments and views that carry all of them (?tag=),
           in both modes. -->
      <div v-if="tagRow.length" class="tag-filter" role="group" :aria-label="t('tags.filter')">
        <button
          v-for="c in tagRow" :key="c.tag" type="button" class="tag-pick" :class="{ on: pickedTags.includes(c.tag) }"
          :aria-pressed="pickedTags.includes(c.tag)" @click="toggleTag(c.tag)"
        >{{ c.tag }}<span class="n">{{ c.n }}</span></button>
        <button v-if="pickedTags.length" type="button" class="tag-clear" @click="pickedTags = []">{{ t('tags.clear') }}</button>
      </div>

      <!-- ═══ Mode 2: Full-width Views Catalog ═══ -->
      <ProjectViewsCatalog
        v-if="mode === 'views'"
        :project="project"
        :views="taggedViews"
        :sections="sections"
        :jobs="taggedJobs"
        :initial-section="picked"
        :active-tags="pickedTags"
        @pick-section="(s) => (picked = s)"
        @move-view="dropView"
      />

      <!-- ═══ Mode 1: Streamlined Experiments View ═══ -->
      <template v-else>
        <!-- Wrappable section pills: all sections stay visible without horizontal cutoff -->
        <nav
          v-if="sections.length || sectionsQuery.isLoading.value"
          class="section-bar"
          :class="{ dragging }"
          :aria-label="t('sections.title')"
        >
          <button type="button" class="sec-pill" :class="{ on: picked === '' }" @click="picked = ''">
            <span>{{ t('sections.all') }}</span>
            <span class="count">{{ taggedJobs.length }}</span>
          </button>

          <button
            v-for="s in sections"
            :key="s.name"
            type="button"
            class="sec-pill target"
            :class="{
              on: picked === s.name,
              over: !draggingSection && dragOver === s.name,
              moving: draggingSection === s.name,
              'ins-before': insertAt?.name === s.name && !insertAt.after,
              'ins-after': insertAt?.name === s.name && insertAt.after,
            }"
            :title="ruleHint(s)"
            :draggable="s.name !== 'unsorted' ? 'true' : undefined"
            @click="picked = picked === s.name ? '' : s.name"
            @dragstart.stop="s.name !== 'unsorted' && onSectionDrag(s.name, $event)"
            @dragend.stop="draggingSection = ''; insertAt = null"
            @dragover.prevent="onTabOver(s.name, $event)"
            @dragleave="dragOver = dragOver === s.name ? '' : dragOver"
            @drop.prevent="onDrop(s.name, $event)"
          >
            <StatusDot
              v-if="sectionState.get(s.name)"
              :status="sectionState.get(s.name)!"
              kind="job"
              :size="6"
              :still="sectionState.get(s.name) !== 'running'"
            />
            <span>{{ sectionLabel(s.name) }}</span>
            <span class="count">{{ sectionCount(s) }}</span>
          </button>

          <form v-if="adding" class="new-section" @submit.prevent="createSection">
            <input
              ref="newInput"
              v-model="newSection"
              :placeholder="t('sections.new_placeholder')"
              :aria-label="t('sections.new')"
              @keydown.esc="closeAdding"
              @blur="!newSection.trim() && closeAdding()"
            >
          </form>
          <button
            v-else-if="sections.length"
            type="button"
            class="add"
            :title="t('sections.new')"
            :aria-label="t('sections.new')"
            @click="openAdding"
          >
            <v-icon size="15">mdi-plus</v-icon>
          </button>

          <span v-if="dragging" class="hint">{{ t('sections.drag_hint') }}</span>
        </nav>

        <!-- Optional section overview cards (collapsed by default so jobs stay above the fold) -->
        <SectionCards
          v-if="cardsOpen && sections.length"
          :sections="sections"
          :jobs="taggedJobs"
          :views="taggedViews"
          :drafts="pickedTags.length ? [] : allDrafts"
          :single="showPreviewPane"
          :hide-empty="pickedTags.length > 0"
          @pick="(s) => { picked = s; cardsOpen = false }"
          @open-views="openSectionViews"
          @drag="onViewDrag"
          @dragend="draggingView = ''"
        />

        <StaleStrip :targets="stale" />

        <!-- Open drafts for this project/section -->
        <section v-if="projectDrafts.length && !pickedTags.length" class="mb-3">
          <div class="bucket-title">{{ t('drafts.open', { n: projectDrafts.length }) }}</div>
          <DraftRows :drafts="projectDrafts" />
        </section>

        <!-- Unified compact filter toolbar: search + status chips + section views shortcut -->
        <div v-if="projectJobs.length" class="filter-bar">
          <div class="search-box">
            <v-icon size="16" class="search-icon">mdi-magnify</v-icon>
            <input
              ref="searchField"
              v-model="searchQuery"
              type="text"
              class="search-input"
              :placeholder="t('project.search_note')"
              :aria-label="t('project.search_note')"
              @keydown.esc="searchQuery = ''"
            >
            <button
              v-if="searchQuery"
              type="button"
              class="search-clear"
              :aria-label="t('common.close')"
              @click="searchQuery = ''"
            >
              <v-icon size="14">mdi-close</v-icon>
            </button>
          </div>

          <StatusLegend v-model="statusPick" :jobs="searched" class="status-inline" />

          <button
            v-if="picked && pickedSectionViews.length"
            type="button"
            class="section-views-chip"
            @click="openSectionViews(picked)"
          >
            <v-icon size="13">mdi-table-eye</v-icon>
            <span>{{ t('project.tab_views') }} {{ pickedSectionViews.length }}</span>
          </button>
        </div>

        <template v-if="groups.length">
          <section v-for="g in groups" :key="g.bucket" class="mb-4">
            <div class="bucket-title">{{ t('overview.bucket_' + g.bucket) }}</div>
            <JobList
              :jobs="g.jobs"
              :common="common"
              :show-project="false"
              :draggable="sections.length > 0"
              :previewable="canPreview"
              :active-tags="pickedTags"
              :selected-id="focusedId"
              :preview-id="showPreviewPane ? previewId : ''"
              @open="openJob"
              @preview="togglePreviewJob"
            />
          </section>
        </template>
        <div v-else-if="projectJobs.length" class="empty text-body-2">{{ t('overview.no_match') }}</div>
        <v-card v-else-if="!loading" class="pa-8 text-center" variant="flat">
          <ChibiMascot :size="64" mood="happy" class="mb-2" />
          <div class="text-h6 mb-1">{{ t('project.no_jobs') }}</div>
          <div class="text-body-2 text-on-surface-variant">{{ t('project.no_jobs_hint') }}</div>
          <code class="d-inline-block mt-3 text-caption">runq draft job.yaml</code>
        </v-card>

        <!-- Archived jobs of this project (collapsed by default) -->
        <div class="mt-6">
          <button type="button" class="archived-toggle" :aria-expanded="archivedOpen" @click="archivedOpen = !archivedOpen">
            <v-icon size="14">mdi-archive-outline</v-icon>
            <span>{{ t('archive.jobs_history') }}</span>
            <v-icon size="14">{{ archivedOpen ? 'mdi-chevron-up' : 'mdi-chevron-down' }}</v-icon>
          </button>
          <div v-if="archivedOpen" class="mt-1">
            <div
              v-for="j in archivedJobs"
              :key="j.id"
              class="d-flex align-center ga-2 px-3 py-1 rounded cursor-pointer archived-row"
              role="link"
              tabindex="0"
              :aria-label="t('a11y.open_job', { id: j.id.slice(0, 8) })"
              @click="openJob(j)"
              @keydown.enter="openJob(j)"
            >
              <code class="archived-id">{{ j.id.slice(0, 8) }}</code>
              <JobNote class="text-body-2 flex-grow-1" :note="j.name" :description="j.description" />
              <v-btn size="x-small" variant="text" @click.stop="unarchiveJob(j.id)">{{ t('archive.unarchive') }}</v-btn>
            </div>
            <v-pagination
              v-if="(archivedQuery.data.value?.total ?? 0) > 25"
              v-model="archivedPage"
              :length="Math.ceil((archivedQuery.data.value?.total ?? 0) / 25)"
              density="compact"
            />
          </div>
        </div>
      </template>
    </div>

    <!-- On-demand sticky right preview: stretches with the grid so sticky works all the way down -->
    <div v-if="showPreviewPane" class="side-col">
      <JobPreview :key="previewId" :job-id="previewId" @close="closePreview" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, watch, nextTick } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useDisplay } from 'vuetify'
import { useQueryClient } from '@tanstack/vue-query'
import { useProjectStore } from '@/stores/projects'
import { useSnackbar } from '@/composables/useSnackbar'
import { useJobsListQuery, useArchivedJobsQuery, useProjectJobsQuery, useJobActions } from '@/queries/useJobQueries'
import { useViewsQuery } from '@/queries/useViewQueries'
import { useDraftsQuery, useSectionsQuery } from '@/queries/useDraftQueries'
import { useListKeys } from '@/composables/useListKeys'
import { sectionsApi } from '@/apis/sections'
import { viewsApi } from '@/apis/views'
import { qk } from '@/queries/keys'
import { staleTargets } from '@/utils/freshness'
import { hasAllTags, parseTagQuery, tagCounts } from '@/utils/tags'
import { sectionDots } from '@/utils/sectionDots'
import { useNavRoom } from '@/composables/useNavRoom'
import { commonWordsByProject, filterJobs, groupJobs, SPLIT_MIN_WIDTH } from './jobListView'
import type { JobSummary, Section } from '@/types/api'
import JobList from '@/components/JobList.vue'
import JobNote from '@/components/JobNote.vue'
import ProjectDot from '@/components/ProjectDot.vue'
import StatusDot from '@/components/StatusDot.vue'
import DraftRows from '@/components/DraftRows.vue'
import SectionCards from '@/components/SectionCards.vue'
import ProjectViewsCatalog from '@/components/ProjectViewsCatalog.vue'
import StatusLegend from '@/components/StatusLegend.vue'
import StaleStrip from '@/components/StaleStrip.vue'
import ChibiMascot from '@/components/ChibiMascot.vue'
import JobPreview from '@/components/JobPreview.vue'

const CARDS_STORAGE_KEY = 'runq:section-cards-open'
/** Below this width the list beside the preview takes the navigation's room. */
const PREVIEW_ROOM_BELOW = 1440

const props = defineProps<{ project: string }>()
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projectStore = useProjectStore()
const snack = useSnackbar()
const qc = useQueryClient()
const { width } = useDisplay()

// ── Declare all state refs before watchers (guards against setup TDZ) ──
const archivedOpen = ref(false)
const archivedPage = ref(1)
const searchQuery = ref('')
const statusPick = ref('')
const picked = ref(typeof route.query.section === 'string' ? route.query.section : '')
const dragging = ref(false)
const dragOver = ref('')
const adding = ref(false)
const newSection = ref('')
const newInput = ref<HTMLInputElement>()
const draggingView = ref('')
const draggingSection = ref('')
const insertAt = ref<{ name: string; after: boolean } | null>(null)
const focusedId = ref('')
const cardsOpen = ref(false)
try {
  cardsOpen.value = localStorage.getItem(CARDS_STORAGE_KEY) === 'true'
} catch { /* private mode */ }

const mode = computed<'experiments' | 'views'>(() =>
  route.query.tab === 'views' ? 'views' : 'experiments',
)

function setMode(next: 'experiments' | 'views', sectionOverride?: string) {
  const sec = sectionOverride !== undefined ? sectionOverride : picked.value
  router.replace({
    query: {
      ...route.query,
      tab: next === 'views' ? 'views' : undefined,
      section: sec || undefined,
      exp: next === 'views' ? undefined : route.query.exp,
    },
  })
}

function openSectionViews(section: string) {
  picked.value = section
  setMode('views', section)
}

function toggleCards() {
  cardsOpen.value = !cardsOpen.value
  try {
    localStorage.setItem(CARDS_STORAGE_KEY, String(cardsOpen.value))
  } catch { /* private mode */ }
}

// ── Server state ──
const projectArchived = computed(() => !!projectStore.focused?.archived)
const listQuery = useJobsListQuery()
const archivedQuery = useArchivedJobsQuery(() => props.project, archivedOpen, archivedPage)
const scopedQuery = useProjectJobsQuery(() => props.project, () => !projectArchived.value)
const jobActions = useJobActions()
const draftsQuery = useDraftsQuery()
const viewsQuery = useViewsQuery(() => props.project)
const sectionsQuery = useSectionsQuery(() => props.project)

const archivedJobs = computed(() => archivedQuery.data.value?.items ?? [])
const scopedJobs = computed(() => scopedQuery.data.value ?? [])
const loading = computed(() => listQuery.isLoading.value)
const sections = computed<Section[]>(() => sectionsQuery.data.value ?? [])
const projectViews = computed(() => (Array.isArray(viewsQuery.data.value) ? viewsQuery.data.value : []))
const projectJobs = computed(() =>
  projectArchived.value
    ? scopedJobs.value
    : (listQuery.data.value ?? []).filter((j) => j.project === props.project),
)
const allDrafts = computed(() =>
  (draftsQuery.data.value ?? []).filter((d) => d.project === props.project && !d.into && d.status === 'open'),
)
const projectDrafts = computed(() =>
  allDrafts.value.filter((d) => !picked.value || (d.section || 'unsorted') === picked.value),
)
const pickedSectionViews = computed(() =>
  picked.value ? taggedViews.value.filter((v) => v.in_section === picked.value) : [],
)

// ── Tags: one row of the tags this project's experiments and views use;
// the picked ones (?tag=a,b) filter both, several = all of them. ──
const pickedTags = computed<string[]>({
  get: () => parseTagQuery(route.query.tag),
  set: (list) => { router.replace({ query: { ...route.query, tag: list.length ? list.join(',') : undefined } }) },
})
function toggleTag(tag: string) {
  const now = pickedTags.value
  pickedTags.value = now.includes(tag) ? now.filter((x) => x !== tag) : [...now, tag]
}
const tagRow = computed(() => {
  const counts = tagCounts([...projectJobs.value, ...projectViews.value])
  // a picked tag no longer in use still shows, so it can be unpicked
  for (const tg of pickedTags.value) if (!counts.some((c) => c.tag === tg)) counts.push({ tag: tg, n: 0 })
  return counts
})
const taggedJobs = computed(() => projectJobs.value.filter((j) => hasAllTags(j.tags, pickedTags.value)))
const taggedViews = computed(() => projectViews.value.filter((v) => hasAllTags(v.tags, pickedTags.value)))
// With tags picked, a section pill counts the experiments the filter keeps.
const sectionCount = (s: Section) => (pickedTags.value.length
  ? taggedJobs.value.filter((j) => (j.section || 'unsorted') === s.name).length
  : s.jobs)
const stale = computed(() => staleTargets(projectJobs.value))

// A dot on a section pill only when it says something: blue while an
// experiment in it runs, red when one failed (sectionDots).
const sectionState = computed(() => sectionDots(projectJobs.value))

function closeAdding() {
  adding.value = false
  newSection.value = ''
}

watch(() => props.project, () => {
  archivedOpen.value = false
  archivedPage.value = 1
  picked.value = typeof route.query.section === 'string' ? route.query.section : ''
  focusedId.value = ''
  closeAdding()
  projectStore.ensure(props.project)
}, { immediate: true })

watch(() => route.query.section, (s) => {
  picked.value = typeof s === 'string' ? s : ''
})
watch(picked, (s) => {
  statusPick.value = ''
  if ((route.query.section ?? '') !== s) {
    router.replace({ query: { ...route.query, section: s || undefined } })
  }
})

// ── On-demand Preview Pane (?exp=<id>) — closed by default so list gets 100% width ──
const canPreview = computed(() => width.value >= SPLIT_MIN_WIDTH)
const previewId = computed({
  get: () => {
    const q = typeof route.query.exp === 'string' ? route.query.exp : ''
    return q && projectJobs.value.some((j) => j.id === q) ? q : ''
  },
  set: (id: string) => {
    router.replace({ query: { ...route.query, exp: id || undefined } })
  },
})
const showPreviewPane = computed(() => mode.value === 'experiments' && canPreview.value && !!previewId.value)
// Navigation, list and preview are the three bands: with the preview open,
// a window that is still tight gives the navigation's room to the list (and
// the section overview is one card per row).
useNavRoom(() => showPreviewPane.value && width.value < PREVIEW_ROOM_BELOW)

function togglePreviewJob(j: JobSummary) {
  focusedId.value = j.id
  previewId.value = previewId.value === j.id ? '' : j.id
}
function togglePreviewById(id: string) {
  previewId.value = previewId.value === id ? '' : id
}
function closePreview(): boolean {
  if (!previewId.value) return false
  previewId.value = ''
  return true
}

// Finder Quick Look style: if preview is already open, arrowing ↑↓ follows it
watch(focusedId, (id) => {
  if (id && previewId.value) previewId.value = id
})

async function toggleProjectArchive() {
  try {
    if (projectArchived.value) {
      await projectStore.unarchive(props.project)
      snack.success(t('archive.project_back'))
    } else {
      await projectStore.archive(props.project)
      snack.undoable(t('archive.project_done'), () => void toggleProjectArchive())
    }
    await Promise.all([...(archivedOpen.value ? [archivedQuery.refetch()] : []), scopedQuery.refetch(), listQuery.refetch()])
  } catch (e: any) { snack.error(e?.message || t('common.error')) }
}

async function unarchiveJob(id: string) {
  try {
    await jobActions.unarchive.mutateAsync({ id, project: props.project })
    snack.success(t('archive.job_back'))
  } catch (e: any) { snack.error(e?.message || t('common.error')) }
}

async function openAdding() {
  adding.value = true
  await nextTick()
  newInput.value?.focus()
}

function sectionLabel(name: string) {
  return name === 'unsorted' ? t('sections.unsorted') : name
}
function ruleHint(s: Section) {
  return (s.rules ?? []).map((r) => `${r.kind} ${r.pattern}`).join('\n') || undefined
}

function onViewDrag(name: string, e: DragEvent) {
  draggingView.value = name
  e.dataTransfer?.setData('application/x-runq-view', name)
  dragging.value = true
}
async function dropView(name: string, section: string) {
  const from = projectViews.value.find((v) => v.name === name)?.in_section ?? ''
  const to = section === 'unsorted' ? '' : section
  if (from === to) return
  const refresh = () => void qc.invalidateQueries({ queryKey: qk.views(props.project) })
  try {
    await viewsApi.moveSection(props.project, name, to)
    refresh()
    snack.undoable(t('views.filed', { section: to ? sectionLabel(to) : t('views.project_level') }), () => {
      viewsApi.moveSection(props.project, name, from).then(refresh).catch((err: any) => snack.error(err?.message || t('common.error')))
    })
  } catch (err: any) { snack.error(err?.message || t('common.error')) }
}

function onSectionDrag(name: string, e: DragEvent) {
  draggingSection.value = name
  e.dataTransfer?.setData('application/x-runq-section', name)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}
function onTabOver(name: string, e: DragEvent) {
  if (!draggingSection.value) { dragOver.value = name; return }
  const box = (e.currentTarget as HTMLElement).getBoundingClientRect()
  const after = name === 'unsorted' || e.clientX > box.left + box.width / 2
  insertAt.value = name === draggingSection.value ? null : { name, after }
}
const orderOf = () => sections.value.map((s) => s.name).filter((n) => n !== 'unsorted')
async function saveOrder(names: string[]) {
  const key = qk.sections(props.project)
  const before = qc.getQueryData<Section[]>(key)
  if (before) {
    const by = new Map(before.map((s) => [s.name, s]))
    qc.setQueryData(key, [...before.filter((s) => s.name === 'unsorted'), ...names.map((n) => by.get(n)!).filter(Boolean)])
  }
  try {
    await sectionsApi.order(props.project, names)
  } finally {
    void qc.invalidateQueries({ queryKey: key })
  }
}
async function dropSection(target: string, after: boolean) {
  const moving = draggingSection.value
  draggingSection.value = ''
  insertAt.value = null
  const old = orderOf()
  const next = old.filter((n) => n !== moving)
  const at = target === 'unsorted' ? 0 : next.indexOf(target) + (after ? 1 : 0)
  next.splice(at, 0, moving)
  if (next.join('\n') === old.join('\n')) return
  try {
    await saveOrder(next)
    snack.undoable(t('sections.reordered'), () => {
      saveOrder(old).catch((err: any) => snack.error(err?.message || t('common.error')))
    })
  } catch (err: any) { snack.error(err?.message || t('common.error')) }
}
async function onDrop(section: string, e: DragEvent) {
  dragOver.value = ''
  if (draggingSection.value) { await dropSection(section, insertAt.value?.after ?? true); return }
  const view = draggingView.value || e.dataTransfer?.getData('application/x-runq-view')
  draggingView.value = ''
  if (view) { await dropView(view, section); return }
  const id = e.dataTransfer?.getData('application/x-runq-job') || e.dataTransfer?.getData('text/plain')
  if (!id || !/^(ex|jb)[0-9a-f]{4,}$/.test(id)) return
  const from = projectJobs.value.find((j) => j.id === id)?.section || 'unsorted'
  if (from === section) return
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: qk.jobs })
    void qc.invalidateQueries({ queryKey: qk.sections(props.project) })
  }
  try {
    await sectionsApi.moveJob(id, section)
    refresh()
    snack.undoable(t('sections.moved', { section: sectionLabel(section) }), () => {
      sectionsApi.moveJob(id, from).then(refresh).catch((err: any) => snack.error(err?.message || t('common.error')))
    })
  } catch (err: any) { snack.error(err?.message || t('common.error')) }
}
async function createSection() {
  const name = newSection.value.trim()
  if (!name) return
  try {
    await sectionsApi.create(props.project, name)
    closeAdding()
    void qc.invalidateQueries({ queryKey: qk.sections(props.project) })
  } catch (err: any) { snack.error(err?.message || t('common.error')) }
}

const inSection = computed(() => {
  if (!picked.value || picked.value === '_project') return taggedJobs.value
  return taggedJobs.value.filter((j) => (j.section || 'unsorted') === picked.value)
})
const common = computed(() => commonWordsByProject(projectJobs.value))
const searched = computed(() => filterJobs(inSection.value, searchQuery.value ?? '', new Set()))
const groups = computed(() => groupJobs(
  statusPick.value ? searched.value.filter((j) => j.status === statusPick.value) : searched.value,
  new Date(),
))

const searchField = ref<HTMLInputElement | null>(null)
useListKeys({
  enabled: () => mode.value === 'experiments',
  ids: () => groups.value.flatMap((g) => g.jobs.map((j) => j.id)),
  selected: focusedId,
  open: (id) => router.push({ name: 'job-detail', params: { project: props.project, jobId: id } }),
  preview: (id) => canPreview.value && togglePreviewById(id),
  closePreview,
  focusSearch: () => searchField.value?.focus(),
})

function openJob(j: JobSummary) {
  router.push({ name: 'job-detail', params: { project: j.project || props.project, jobId: j.id } })
}
</script>

<style scoped>
.project-page { margin: 0 auto; }
/* Note: NO align-items: start — .side-col stretches full grid height so
   JobPreview's position: sticky follows scroll all the way down the list. */
.project-page.with-preview {
  display: grid;
  gap: 20px;
  max-width: none;
  grid-template-columns: minmax(0, 1fr) minmax(340px, 32%);
}
.main-col { min-width: 0; }
.side-col { min-width: 0; }

.project-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}
.head-left {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px;
  min-width: 0;
}
.head-right {
  display: flex;
  align-items: center;
  gap: 8px;
}

.mode-tabs {
  display: inline-flex;
  align-items: center;
  padding: 2px;
  border-radius: var(--radius);
  background: rgb(var(--v-theme-surface));
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
  margin-left: 4px;
}
.mode-tab {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  padding: 4px 12px;
  border-radius: var(--radius-sm);
  border: none;
  background: transparent;
  color: rgb(var(--v-theme-on-surface-variant));
  font-size: var(--fs-meta);
  cursor: pointer;
  transition: var(--transition);
}
.mode-tab:hover { color: rgb(var(--v-theme-on-surface)); }
.mode-tab.on {
  background: rgb(var(--v-theme-on-surface), 0.09);
  color: rgb(var(--v-theme-on-surface));
  font-weight: 500;
}
.mode-count {
  font-size: var(--fs-micro);
  font-variant-numeric: tabular-nums;
  opacity: 0.75;
}

.overview-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  padding: 0 10px;
  border-radius: var(--radius);
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
  background: rgb(var(--v-theme-surface));
  color: rgb(var(--v-theme-on-surface-variant));
  font-size: var(--fs-meta);
  cursor: pointer;
  transition: var(--transition);
}
.overview-toggle:hover {
  color: rgb(var(--v-theme-on-surface));
  border-color: rgb(var(--v-theme-on-surface), 0.3);
}
.overview-toggle.on {
  color: rgb(var(--v-theme-primary));
  background: rgb(var(--v-theme-primary), 0.1);
  border-color: rgb(var(--v-theme-primary), 0.45);
}

/* Wrappable section pills — every section stays on screen */
.section-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  margin-bottom: 14px;
}
.sec-pill {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 4px 10px;
  border-radius: var(--radius);
  font-size: var(--fs-meta);
  white-space: nowrap;
  background: rgb(var(--v-theme-surface));
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
  color: rgb(var(--v-theme-on-surface-variant));
  cursor: pointer;
  transition: var(--transition);
}
.sec-pill:hover {
  color: rgb(var(--v-theme-on-surface));
  border-color: rgb(var(--v-theme-on-surface), 0.3);
}
.sec-pill.on {
  color: rgb(var(--v-theme-on-surface));
  background: rgb(var(--v-theme-on-surface), 0.08);
  border-color: rgb(var(--v-theme-on-surface), 0.4);
  font-weight: 500;
}
.sec-pill .count {
  font-size: var(--fs-micro);
  font-variant-numeric: tabular-nums;
  color: rgb(var(--v-theme-on-surface-variant));
  font-weight: 400;
}
.section-bar.dragging .sec-pill.target {
  border-color: rgb(var(--v-theme-primary), 0.4);
}
.sec-pill.target.over {
  color: rgb(var(--v-theme-primary));
  border-color: rgb(var(--v-theme-primary));
  background: rgb(var(--v-theme-primary), 0.12);
}
.sec-pill[draggable='true'] { cursor: grab; }
.sec-pill.moving { opacity: 0.4; }
.sec-pill.ins-before::before,
.sec-pill.ins-after::after {
  content: '';
  position: absolute;
  top: 4px;
  bottom: 4px;
  width: 2px;
  border-radius: 1px;
  background: rgb(var(--v-theme-primary));
}
.sec-pill.ins-before::before { left: -5px; }
.sec-pill.ins-after::after { right: -5px; }
.section-bar .add {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border-radius: var(--radius);
  background: none;
  border: var(--border-hairline) dashed rgb(var(--v-theme-outline-variant));
  cursor: pointer;
  color: rgb(var(--v-theme-on-surface-variant));
}
.section-bar .add:hover {
  background: rgb(var(--v-theme-on-surface), 0.06);
  color: rgb(var(--v-theme-on-surface));
}
.new-section input {
  width: 140px;
  font-size: var(--fs-meta);
  padding: 3px 8px;
  border-radius: var(--radius);
  font-family: inherit;
  outline: none;
  border: var(--border-hairline) solid rgb(var(--v-theme-primary));
  background: transparent;
  color: rgb(var(--v-theme-on-surface));
}
.section-bar .hint {
  font-size: var(--fs-meta);
  color: rgb(var(--v-theme-primary));
  margin-left: 4px;
}

.filter-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
  margin-bottom: 12px;
}
.search-box {
  flex: 1 1 240px;
  max-width: 380px;
  display: flex;
  align-items: center;
  gap: 8px;
  height: 34px;
  padding: 0 10px;
  border-radius: var(--radius);
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
  background: rgb(var(--v-theme-surface));
}
.search-box:focus-within { border-color: rgb(var(--v-theme-primary)); }
.search-icon { color: rgb(var(--v-theme-on-surface-variant)); flex: none; }
.search-input {
  flex: 1;
  min-width: 0;
  border: none;
  outline: none;
  background: transparent;
  color: rgb(var(--v-theme-on-surface));
  font-size: var(--fs-meta);
}
.search-clear {
  display: inline-flex;
  align-items: center;
  background: none;
  border: none;
  padding: 2px;
  cursor: pointer;
  color: rgb(var(--v-theme-on-surface-variant));
}
.status-inline { margin-bottom: 0 !important; }
.section-views-chip {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 3px 10px;
  border-radius: var(--radius);
  font-size: var(--fs-meta);
  color: rgb(var(--v-theme-primary));
  background: rgb(var(--v-theme-primary), 0.08);
  border: var(--border-hairline) solid rgb(var(--v-theme-primary), 0.3);
  cursor: pointer;
}
.section-views-chip:hover {
  border-color: rgb(var(--v-theme-primary), 0.6);
}

.bucket-title {
  font-size: var(--fs-meta);
  color: rgb(var(--v-theme-on-surface-variant));
  padding: 0 4px 4px;
}
.empty { color: rgb(var(--v-theme-on-surface-variant)); padding: 24px 4px; }
.tag-filter { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; margin: 0 0 12px; }
.tag-pick {
  display: inline-flex; align-items: baseline; gap: 5px; padding: 1px 8px; border-radius: var(--radius-sm); cursor: pointer;
  font-size: var(--fs-meta); background: none; color: rgb(var(--v-theme-on-surface-variant));
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
}
.tag-pick .n { font-size: var(--fs-micro); font-variant-numeric: tabular-nums; opacity: 0.75; }
.tag-pick:hover { color: rgb(var(--v-theme-on-surface)); border-color: rgb(var(--v-theme-on-surface), 0.3); }
.tag-pick.on { color: rgb(var(--v-theme-on-surface)); background: rgb(var(--v-theme-on-surface), 0.08); border-color: rgb(var(--v-theme-on-surface), 0.45); }
.tag-clear { font-size: var(--fs-meta); background: none; border: none; cursor: pointer; padding: 1px 4px; color: rgb(var(--v-theme-on-surface-variant)); text-decoration: underline; text-underline-offset: 2px; }
.archived-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--fs-meta);
  color: rgb(var(--v-theme-on-surface-variant));
  background: none;
  border: none;
  cursor: pointer;
  padding: 4px;
}
.archived-row:hover { background: rgb(var(--v-theme-on-surface), 0.04); }
.archived-id {
  font-family: var(--font-mono);
  font-size: var(--fs-meta);
  color: rgb(var(--v-theme-on-surface-variant));
  background: none;
}
</style>
