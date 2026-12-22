<template>
  <div class="project-page" @dragstart="onDragStart" @dragend="endDrag">
    <header class="project-head">
      <ProjectDot :project="project" :size="12" />
      <h1>{{ project }}</h1>
      <div class="modes" role="tablist">
        <button v-for="m in (['flows', 'views'] as const)" :key="m" type="button" role="tab" class="mode" :class="{ on: mode === m }" :aria-selected="mode === m" @click="setMode(m)">
          {{ t('project.tab_' + m) }}<span class="n">{{ m === 'flows' ? matched.length : matchedViews.length }}</span>
        </button>
      </div>
      <v-spacer />
      <label class="search">
        <v-icon size="16">mdi-magnify</v-icon>
        <input ref="searchInput" v-model="search" :placeholder="t('project.search')" :aria-label="t('project.search')" @keydown.esc="search = ''">
      </label>
      <button type="button" class="quiet-btn" @click="toggleProjectArchive">{{ t(projectArchived ? 'archive.unarchive' : 'archive.archive') }}</button>
    </header>

    <div class="filters">
    <!-- Every section, wrapped, never cut off; also where a dragged flow or
         view lands. -->
    <nav v-if="sections.length" class="pills" :class="{ dragging: !!drag }" :aria-label="t('sections.title')">
      <button type="button" class="pill" :class="{ on: !picked }" @click="picked = ''">{{ t('sections.all') }}<span class="n">{{ mode === 'flows' ? matched.length : matchedViews.length }}</span></button>
      <button
        v-for="s in sections" :key="s.name" type="button" class="pill" :class="{
          on: picked === s.name, over: drag?.kind !== 'section' && over === s.name,
          'ins-before': insert?.name === s.name && !insert.after, 'ins-after': insert?.name === s.name && insert.after,
        }"
        :title="(s.rules ?? []).map((r) => `${r.kind} ${r.pattern}`).join('\n') || undefined"
        :draggable="s.name !== 'unsorted'" @click="picked = picked === s.name ? '' : s.name"
        @dragstart.stop="(e) => dragSection(s.name, e)" @dragend.stop="endDrag" @dragover.prevent="(e) => dragOver(s.name, e)"
        @dragleave="over = over === s.name ? '' : over" @drop.prevent="onDrop(s.name)"
      >
        <StatusDot v-if="dots.get(s.name)" :status="dots.get(s.name)!" kind="job" :size="6" :still="dots.get(s.name) !== 'running'" />
        {{ sectionLabel(s.name) }}<span class="n">{{ mode === 'flows' ? countIn(s.name) : viewsIn(s.name).length }}</span>
      </button>
      <form v-if="adding" @submit.prevent="createSection">
        <input ref="newInput" v-model="newSection" class="new" :placeholder="t('sections.new_placeholder')" :aria-label="t('sections.new')" @keydown.esc="adding = false" @blur="!newSection.trim() && (adding = false)">
      </form>
      <button v-else type="button" class="pill add" :title="t('sections.new')" :aria-label="t('sections.new')" @click="openAdding"><v-icon size="15">mdi-plus</v-icon></button>
    </nav>

    <div v-if="tagRow.length" class="tags" role="group" :aria-label="t('tags.filter')">
      <button v-for="c in tagRow" :key="c.tag" type="button" class="tag" :class="{ on: pickedTags.includes(c.tag) }" :aria-pressed="pickedTags.includes(c.tag)" @click="toggleTag(c.tag)">{{ c.tag }}<span class="n">{{ c.n }}</span></button>
    </div>
    </div>
    <!-- What the filters leave, in one line, and one way out of them all -->
    <div v-if="filtering && !loading" class="left">
      {{ mode === 'flows' ? t('project.shown', { n: shownFlows, all: flows.length }) : t('project.shown', { n: shownViews, all: projectViews.length }) }}
      <button v-if="outside" type="button" class="quiet-btn link" @click="picked = ''">{{ t('project.outside', { n: outside }) }}</button>
      <button type="button" class="quiet-btn link" @click="clearAll">{{ t('tags.clear') }}</button>
    </div>

    <!-- ═ Views, grouped by section ═ -->
    <template v-if="mode === 'views'">
      <section v-for="g in viewGroups" :key="g.key" class="group">
        <div class="group-title">
          <router-link v-if="g.section" :to="{ query: { section: g.section } }">{{ g.label }}</router-link><template v-else>{{ g.label }}</template>
        </div>
        <ViewCards :views="g.views" :active-tags="pickedTags" />
      </section>
      <div v-if="!viewGroups.length" class="quiet">{{ t(projectViews.length ? 'views.empty_filter' : 'views.empty_project') }}</div>
    </template>

    <template v-else>
      <StaleStrip :targets="staleTargets(runs)" />
      <!-- ═ A section: its views, then its flows as graphs with their tables ═ -->
      <template v-if="picked">
        <ViewCards v-if="viewsIn(picked).length" class="group" :views="viewsIn(picked)" :active-tags="pickedTags" />
        <div class="flow-cards"><FlowCard v-for="f in inSection" :key="f.key" :flow="f" :active-tags="pickedTags" /></div>
        <div v-if="!inSection.length && !loading" class="quiet">{{ t(matched.length === flows.length ? 'project.empty_section' : 'overview.no_match') }}</div>
      </template>
      <!-- ═ All: every flow as a row, what moved last on top ═ -->
      <template v-else>
        <section v-for="g in groups" :key="g.bucket" class="group">
          <div class="group-title">{{ t('overview.bucket_' + g.bucket) }}</div>
          <FlowRows :flows="g.flows" show-section :active-tags="pickedTags" :selected="focused" :why="found.why" />
        </section>
        <div v-if="flows.length && !groups.length && !found.away.length && !searching" class="quiet">{{ t('overview.no_match') }}</div>
        <div v-if="!flows.length && !loading" class="nothing">
          <ChibiMascot :size="64" mood="happy" />
          <div>{{ t('project.empty') }}</div><code>runq draft flow.yaml</code>
        </div>
      </template>
      <v-skeleton-loader v-if="loading" type="list-item-two-line@5" />

      <section v-if="found.away.length" class="group">
        <div class="group-title">{{ t('archive.runs_history') }}</div>
        <div v-for="a in found.away" :key="a.key" class="archived"><router-link :to="a.to">{{ a.label }} <span class="n">{{ a.mark }}</span></router-link></div>
      </section>

      <div class="archive">
        <button type="button" class="quiet-btn" :aria-expanded="archivedOpen" @click="archivedOpen = !archivedOpen">
          {{ t('archive.runs_history') }}<v-icon size="14">{{ archivedOpen ? 'mdi-chevron-up' : 'mdi-chevron-down' }}</v-icon>
        </button>
        <template v-if="archivedOpen">
          <div v-for="f in archived" :key="f.id" class="archived">
            <router-link :to="{ name: 'flow-run', params: { project, flowRunId: f.id } }">{{ f.flow }} <span class="n">#{{ f.seq }}</span></router-link>
            <span class="when">{{ relativeTime(f.created_at) }}</span>
            <button type="button" class="quiet-btn" @click="unarchive(f.id)">{{ t('archive.unarchive') }}</button>
          </div>
          <v-pagination v-if="(archivedQuery.data.value?.total ?? 0) > 25" v-model="archivedPage" :length="Math.ceil((archivedQuery.data.value?.total ?? 0) / 25)" density="compact" />
        </template>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/vue-query'
import { searchApi } from '@/apis/flowRuns'
import { sectionsApi } from '@/apis/sections'
import { viewsApi } from '@/apis/views'
import { useSectionsQuery } from '@/queries/useDraftQueries'
import { useArchivedFlowRunsQuery, useFlowRunActions, useProjectFlowRunsQuery } from '@/queries/useFlowRunQueries'
import { useTablesQuery } from '@/queries/useTableQueries'
import { useViewsQuery } from '@/queries/useViewQueries'
import { qk } from '@/queries/keys'
import { useProjectStore } from '@/stores/projects'
import { useListKeys } from '@/composables/useListKeys'
import { useSnackbar } from '@/composables/useSnackbar'
import ChibiMascot from '@/components/ChibiMascot.vue'
import FlowCard from '@/components/FlowCard.vue'
import FlowRows from '@/components/FlowRows.vue'
import ProjectDot from '@/components/ProjectDot.vue'
import StaleStrip from '@/components/StaleStrip.vue'
import StatusDot from '@/components/StatusDot.vue'
import ViewCards from '@/components/ViewCards.vue'
import { FLOW_DRAG, SECTION_DRAG, VIEW_DRAG } from '@/utils/drag'
import { flowsOf, foundFlows, groupFlows, matchesFlow, parseSearch } from '@/utils/flows'
import { staleTargets } from '@/utils/freshness'
import { relativeTime } from '@/utils/relativeTime'
import { sectionDots } from '@/utils/sectionDots'
import { hasAllTags, parseTagQuery, tagCounts } from '@/utils/tags'
import type { Section } from '@/types/api'

/** A project: all its flows as rows; a section (?section=) as its views and
 *  its flows' graphs with the tables they fill; or (?tab=views) every view. */
const props = defineProps<{ project: string }>()
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const qc = useQueryClient()
const snack = useSnackbar()
const store = useProjectStore()

const put = (q: Record<string, string | undefined>) => void router.replace({ query: { ...route.query, ...q } })
const mode = computed<'flows' | 'views'>(() => (route.query.tab === 'views' ? 'views' : 'flows'))
const setMode = (m: 'flows' | 'views') => put({ tab: m === 'views' ? 'views' : undefined })
const picked = computed({
  get: () => (typeof route.query.section === 'string' ? route.query.section : ''),
  set: (s: string) => put({ section: s || undefined }),
})

const projectArchived = computed(() => !!store.focused?.archived)
const runsQuery = useProjectFlowRunsQuery(() => props.project, () => !projectArchived.value)
const tablesQuery = useTablesQuery(() => props.project)
const viewsQuery = useViewsQuery(() => props.project)
const sectionsQuery = useSectionsQuery(() => props.project)
const loading = computed(() => runsQuery.isLoading.value)
const runs = computed(() => runsQuery.data.value ?? [])
const sections = computed<Section[]>(() => sectionsQuery.data.value ?? [])
const projectViews = computed(() => (Array.isArray(viewsQuery.data.value) ? viewsQuery.data.value : []))
const flows = computed(() => flowsOf(runs.value, tablesQuery.data.value ?? []))
const dots = computed(() => sectionDots(flows.value.map((f) => f.latest)))

// ── Tags (?tag=a,b): several keep what carries all of them. ──
const pickedTags = computed<string[]>({
  get: () => parseTagQuery(route.query.tag),
  set: (list) => put({ tag: list.length ? list.join(',') : undefined }),
})
const toggleTag = (tag: string) => { pickedTags.value = pickedTags.value.includes(tag) ? pickedTags.value.filter((x) => x !== tag) : [...pickedTags.value, tag] }
const tagRow = computed(() => {
  const counts = tagCounts([...flows.value, ...projectViews.value])
  for (const tg of pickedTags.value) if (!counts.some((c) => c.tag === tg)) counts.push({ tag: tg, n: 0 })
  return counts
})
const tagged = computed(() => flows.value.filter((f) => hasAllTags(f.tags, pickedTags.value)))
const taggedViews = computed(() => projectViews.value.filter((v) => hasAllTags(v.tags, pickedTags.value)))

// ── Search (?q=): names, notes and tags on the page at once; runs, job
// numbers, cells' params and archived flows from the server. ──
const search = ref('')
const asked = ref('')
watch(() => route.query.q, (q) => { const s = typeof q === 'string' ? q : ''; if (s !== search.value.trim()) search.value = s }, { immediate: true })
let timer = 0
watch(search, (q) => {
  window.clearTimeout(timer)
  timer = window.setTimeout(() => {
    asked.value = parseSearch(q).words.join(' ')
    if ((route.query.q ?? '') !== q.trim()) put({ q: q.trim() || undefined })
  }, 150)
}, { immediate: true })
onBeforeUnmount(() => window.clearTimeout(timer))
const searchQuery = useQuery({
  queryKey: computed(() => qk.search(asked.value, props.project)),
  queryFn: ({ signal }) => searchApi.inProject(props.project, asked.value, { signal }),
  enabled: computed(() => !!asked.value), placeholderData: keepPreviousData, staleTime: 10_000,
})
const words = computed(() => parseSearch(search.value).words.join(' '))
const searching = computed(() => words.value !== asked.value || searchQuery.isFetching.value)
const found = computed(() => foundFlows(words.value && words.value === asked.value ? searchQuery.data.value : null, flows.value))
const matched = computed(() => tagged.value.filter((f) => matchesFlow(f, search.value, found.value.why)))
const matchedViews = computed(() => {
  const ws = parseSearch(search.value).words
  return taggedViews.value.filter((v) => { const hay = [v.title, v.name, v.in_section, ...(v.tags ?? [])].join('\n').toLowerCase(); return ws.every((w) => hay.includes(w)) })
})

const inSection = computed(() => matched.value.filter((f) => f.section === picked.value))
const countIn = (s: string) => matched.value.filter((f) => f.section === s).length
const viewsIn = (s: string) => matchedViews.value.filter((v) => (v.in_section ?? '') === s)
const sectionLabel = (n: string) => (n === 'unsorted' ? t('sections.unsorted') : n)
const viewGroups = computed(() => [
  ...sections.value.map((s) => ({ key: s.name, section: s.name, label: sectionLabel(s.name), views: viewsIn(s.name) })),
  { key: '', section: '', label: t('views.project_level_group'), views: viewsIn('') },
].filter((g) => g.views.length && (!picked.value || g.section === picked.value)))

const searchInput = ref<HTMLInputElement>()
const groups = computed(() => groupFlows(matched.value, new Date()))

const filtering = computed(() => !!(picked.value || pickedTags.value.length || search.value.trim()))
const shownFlows = computed(() => (picked.value ? inSection.value : matched.value).length)
const shownViews = computed(() => (picked.value ? viewsIn(picked.value) : matchedViews.value).length)
/** a search or tag inside a section: what it would find outside */
const outside = computed(() => {
  if (!picked.value || !(search.value.trim() || pickedTags.value.length)) return 0
  return mode.value === 'flows' ? matched.value.length - inSection.value.length : matchedViews.value.length - shownViews.value
})
function clearAll() { search.value = ''; put({ q: undefined, section: undefined, tag: undefined }) }
const focused = ref('')
useListKeys({
  ids: () => (mode.value === 'flows' && !picked.value ? groups.value.flatMap((g) => g.flows.map((f) => f.key)) : []),
  selected: focused,
  open: (key) => {
    const f = flows.value.find((x) => x.key === key)
    if (f) void router.push({ name: 'flow-run', params: { project: props.project, flowRunId: f.latest.id } })
  },
  focusSearch: () => searchInput.value?.focus(),
})

watch(() => props.project, (p) => { store.ensure(p) }, { immediate: true })

// ── Drag: a flow or a view onto a section files it there; a section onto
// another reorders. All undoable. ──
type Drag = { kind: 'flow' | 'view' | 'section'; id: string }
const drag = ref<Drag | null>(null)
const over = ref('')
const insert = ref<{ name: string; after: boolean } | null>(null)
function onDragStart(e: DragEvent) {
  const dt = e.dataTransfer
  if (!dt) return
  for (const [type, kind] of [[FLOW_DRAG, 'flow'], [VIEW_DRAG, 'view']] as const) {
    const id = dt.getData(type)
    if (id) { drag.value = { kind, id }; dt.effectAllowed = 'move' }
  }
}
function dragSection(name: string, e: DragEvent) {
  e.dataTransfer?.setData(SECTION_DRAG, name)
  drag.value = { kind: 'section', id: name }
}
function endDrag() { drag.value = null; over.value = ''; insert.value = null }
function dragOver(name: string, e: DragEvent) {
  if (drag.value?.kind !== 'section') { over.value = name; return }
  const box = (e.currentTarget as HTMLElement).getBoundingClientRect()
  insert.value = name === drag.value.id ? null : { name, after: name === 'unsorted' || e.clientX > box.left + box.width / 2 }
}
const oops = (e: any) => snack.error(e?.message || t('common.error'))
async function onDrop(section: string) {
  const what = drag.value, at = insert.value
  endDrag()
  if (!what) return
  try {
    if (what.kind === 'section') await reorder(what.id, section, at?.after ?? true)
    else if (what.kind === 'view') await fileView(what.id, section)
    else await fileFlow(what.id, section)
  } catch (e) { oops(e) }
}
async function fileFlow(key: string, to: string) {
  const f = flows.value.find((x) => x.key === key)
  if (!f || f.section === to) return
  const move = async (from: string, dest: string) => {
    await sectionsApi.moveFlow(props.project, from, f.flow, dest)
    void qc.invalidateQueries({ queryKey: qk.flowRuns })
    void qc.invalidateQueries({ queryKey: qk.tables(props.project) })
    void qc.invalidateQueries({ queryKey: qk.sections(props.project) })
  }
  await move(f.section, to)
  snack.undoable(t('sections.moved', { section: sectionLabel(to) }), () => { move(to, f.section).catch(oops) })
}
async function fileView(name: string, section: string) {
  const from = projectViews.value.find((v) => v.name === name)?.in_section ?? ''
  const to = section === 'unsorted' ? '' : section
  if (from === to) return
  const move = async (dest: string) => {
    await viewsApi.moveSection(props.project, name, dest)
    void qc.invalidateQueries({ queryKey: qk.views(props.project) })
  }
  await move(to)
  snack.undoable(t('views.filed', { section: to || t('views.project_level') }), () => { move(from).catch(oops) })
}
async function reorder(moving: string, target: string, after: boolean) {
  const old = sections.value.map((s) => s.name).filter((n) => n !== 'unsorted')
  const next = old.filter((n) => n !== moving)
  next.splice(target === 'unsorted' ? 0 : next.indexOf(target) + (after ? 1 : 0), 0, moving)
  if (next.join('\n') === old.join('\n')) return
  const save = async (names: string[]) => {
    const key = qk.sections(props.project)
    const by = new Map(sections.value.map((s) => [s.name, s]))
    qc.setQueryData(key, ['unsorted', ...names].map((n) => by.get(n)).filter(Boolean))
    try { await sectionsApi.order(props.project, names) } finally { void qc.invalidateQueries({ queryKey: key }) }
  }
  await save(next)
  snack.undoable(t('sections.reordered'), () => { save(old).catch(oops) })
}

const adding = ref(false)
const newSection = ref('')
const newInput = ref<HTMLInputElement>()
async function openAdding() { newSection.value = ''; adding.value = true; await nextTick(); newInput.value?.focus() }
async function createSection() {
  const name = newSection.value.trim()
  if (!name) return
  try {
    await sectionsApi.create(props.project, name)
    adding.value = false
    void qc.invalidateQueries({ queryKey: qk.sections(props.project) })
  } catch (e) { oops(e) }
}

// ── Archive ──
const archivedOpen = ref(false)
const archivedPage = ref(1)
const archivedQuery = useArchivedFlowRunsQuery(() => props.project, archivedOpen, archivedPage)
const archived = computed(() => archivedQuery.data.value?.items ?? [])
const actions = useFlowRunActions()
async function unarchive(id: string) {
  try {
    await actions.unarchive.mutateAsync(id)
    snack.undoable(t('archive.run_back'), () => { actions.archive.mutateAsync(id).catch(oops) })
  } catch (e) { oops(e) }
}
async function toggleProjectArchive() {
  const was = projectArchived.value
  try {
    await (was ? store.unarchive(props.project) : store.archive(props.project))
    snack.undoable(t(was ? 'archive.project_back' : 'archive.project_done'), () => void toggleProjectArchive())
    void runsQuery.refetch()
  } catch (e) { oops(e) }
}
</script>

<style scoped>
.project-head { display: flex; align-items: center; flex-wrap: wrap; gap: 8px 12px; margin-bottom: 14px; }
h1 { margin: 0; font-size: var(--fs-title); font-weight: 500; overflow-wrap: anywhere; }
.modes { display: flex; gap: 4px; margin-left: 8px; }
.mode, .pill, .tag, .quiet-btn {
  display: inline-flex; align-items: center; gap: 6px; border: 1px solid transparent; background: none; cursor: pointer; white-space: nowrap;
  font-family: inherit; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); border-radius: var(--radius); padding: 4px 10px;
}
.mode:hover, .pill:hover, .tag:hover, .quiet-btn:hover { color: rgb(var(--v-theme-on-surface)); }
.mode.on { color: rgb(var(--v-theme-on-surface)); background: rgb(var(--v-theme-on-surface), 0.07); }
.n { font-size: var(--fs-micro); font-variant-numeric: tabular-nums; opacity: 0.75; }
.filters { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 22px; margin-bottom: 12px; }
.pills, .tags { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; }
.left { display: flex; align-items: center; gap: 4px 12px; margin: 0 2px 12px; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.link { text-decoration: underline; text-underline-offset: 3px; }
.pill { border-color: rgb(var(--v-theme-outline-variant)); background: rgb(var(--v-theme-surface)); }
.pill.on { color: rgb(var(--v-theme-on-surface)); border-color: rgb(var(--v-theme-on-surface)); }
.pill.add { padding: 4px 7px; }
.dragging .pill { border-style: dashed; }
.pill.over { background: rgb(var(--v-theme-on-surface), 0.08); color: rgb(var(--v-theme-on-surface)); }
.ins-before { box-shadow: -3px 0 0 -1px rgb(var(--v-theme-primary)); }
.ins-after { box-shadow: 3px 0 0 -1px rgb(var(--v-theme-primary)); }
.new { height: 30px; width: 150px; padding: 0 10px; border: 1px solid rgb(var(--v-theme-primary)); border-radius: var(--radius); background: transparent; color: rgb(var(--v-theme-on-surface)); font: inherit; font-size: var(--fs-meta); outline: none; }
.tag { padding: 1px 8px; font-size: var(--fs-micro); border-color: rgb(var(--v-theme-outline-variant)); border-radius: var(--radius-sm); }
.tag.on { color: rgb(var(--v-theme-on-surface)); border-color: rgb(var(--v-theme-on-surface), 0.6); }
.group { margin-bottom: 20px; }
.group-title { margin: 0 0 6px 2px; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.group-title a { color: inherit; text-decoration: none; }
.group-title a:hover { color: rgb(var(--v-theme-on-surface)); }
.flow-cards { display: flex; flex-direction: column; gap: 14px; }
.quiet { padding: 20px 2px; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.search {
  display: flex; align-items: center; gap: 8px; flex: 0 1 320px; min-width: 180px; height: 32px; padding: 0 10px; border-radius: var(--radius);
  border: 1px solid rgb(var(--v-theme-outline-variant)); background: rgb(var(--v-theme-surface)); color: rgb(var(--v-theme-on-surface-variant));
}
.search:focus-within { border-color: rgb(var(--v-theme-primary)); }
.search input { flex: 1; min-width: 0; border: none; outline: none; background: none; color: rgb(var(--v-theme-on-surface)); font: inherit; font-size: var(--fs-meta); }
.archive { margin-top: 24px; }
.quiet-btn { padding: 4px 6px; }
.archived { display: flex; align-items: center; gap: 12px; min-height: var(--row-h); padding: 0 8px; font-size: var(--fs-meta); }
.archived a { flex: 1; min-width: 0; color: rgb(var(--v-theme-on-surface)); text-decoration: none; }
.archived .when { color: rgb(var(--v-theme-on-surface-variant)); }
</style>
