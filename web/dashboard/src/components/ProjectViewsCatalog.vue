<template>
  <div class="views-catalog">
    <template v-if="views.length">
      <!-- Filter bar: instant keyword filter + wrappable section pills -->
      <div class="catalog-toolbar">
        <div class="search-box">
          <v-icon size="16" class="search-icon">mdi-magnify</v-icon>
          <input
            ref="searchInput"
            v-model="query"
            type="text"
            class="search-input"
            :placeholder="t('views.search_placeholder')"
            :aria-label="t('views.search_placeholder')"
            @keydown.esc="query = ''"
          >
          <button v-if="query" type="button" class="search-clear" :aria-label="t('common.close')" @click="query = ''">
            <v-icon size="14">mdi-close</v-icon>
          </button>
        </div>
      </div>

      <nav v-if="sectionChips.length > 1 || draggingView" class="section-pills" :class="{ dragging: !!draggingView }" :aria-label="t('sections.title')">
        <button
          type="button"
          class="pill"
          :class="{ on: sectionPick === '' }"
          @click="pickSection('')"
        >
          <span>{{ t('views.all_sections') }}</span>
          <span class="pill-n">{{ views.length }}</span>
        </button>

        <button
          v-for="c in sectionChips"
          :key="c.key"
          type="button"
          class="pill target"
          :class="{ on: sectionPick === c.key, over: dragOver === c.key }"
          @click="pickSection(sectionPick === c.key ? '' : c.key)"
          @dragover.prevent="dragOver = c.key"
          @dragleave="dragOver = dragOver === c.key ? '' : dragOver"
          @drop.prevent="onDropChip(c.key)"
        >
          <span>{{ c.label }}</span>
          <span class="pill-n">{{ c.count }}</span>
        </button>

        <span v-if="draggingView" class="drag-hint">{{ t('sections.drag_hint') }}</span>
      </nav>

      <!-- Grouped wide rows: full research titles, zero 3-chip cap -->
      <template v-if="groups.length">
        <section v-for="g in groups" :key="g.key" class="catalog-group">
          <div class="group-head">
            <span class="group-title">{{ g.label }}</span>
            <span class="group-count">{{ g.views.length }}</span>
            <router-link
              v-if="g.section && g.jobCount > 0"
              class="group-jobs-link"
              :to="{ name: 'project', params: { project }, query: { section: g.section } }"
            >
              {{ t('views.open_section_jobs', { n: g.jobCount }) }}
            </router-link>
          </div>

          <div class="row-list catalog-rows" role="list">
            <div
              v-for="v in g.views"
              :key="v.name"
              class="catalog-row"
              role="listitem"
              draggable="true"
              @dragstart="onDragStart(v.name, $event)"
              @dragend="draggingView = ''; dragOver = ''"
            >
              <router-link class="row-main" :to="{ name: 'view', params: { project: v.project, name: v.name } }">
                <v-icon size="16" class="vc-icon" aria-hidden="true">mdi-table-eye</v-icon>
                <div class="vc-body">
                  <span class="vc-title">{{ v.title || v.name }}</span>
                  <TagChips :tags="v.tags" :active="activeTags" />
                  <code v-if="v.title && v.title !== v.name" class="vc-slug">{{ v.name }}</code>
                </div>
              </router-link>

              <div class="vc-tail">
                <v-menu v-if="sections.length" location="bottom end">
                  <template #activator="{ props: mp }">
                    <button
                      v-bind="mp"
                      type="button"
                      class="move-btn"
                      :title="t('views.move_section')"
                      :aria-label="t('views.move_section')"
                    >
                      <v-icon size="14">mdi-folder-outline</v-icon>
                    </button>
                  </template>
                  <v-list density="compact" min-width="180">
                    <v-list-item
                      v-for="opt in moveOptions"
                      :key="opt.value || '_project'"
                      :active="(v.in_section || '') === opt.value"
                      @click="emit('moveView', v.name, opt.value || 'unsorted')"
                    >
                      <v-list-item-title class="text-body-2">{{ opt.label }}</v-list-item-title>
                    </v-list-item>
                  </v-list>
                </v-menu>

                <span class="vc-time">{{ relativeTime(v.updated_at) }}</span>
              </div>
            </div>
          </div>
        </section>
      </template>
      <div v-else class="empty text-body-2">{{ t('views.empty_filter') }}</div>
    </template>

    <v-card v-else class="pa-8 text-center" variant="flat">
      <v-icon size="36" color="on-surface-variant" class="mb-2" style="opacity: 0.5">mdi-table-eye</v-icon>
      <div class="text-h6 mb-1">{{ t('views.empty_project') }}</div>
      <code class="d-inline-block mt-2 text-caption">runq view --spec</code>
    </v-card>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { JobSummary, Section } from '@/types/api'
import type { ViewSummary } from '@/types/views'
import { relativeTime } from '@/utils/relativeTime'
import TagChips from './TagChips.vue'

const PROJECT_KEY = '_project'

const props = defineProps<{
  project: string
  views: ViewSummary[]
  sections: Section[]
  jobs: JobSummary[]
  initialSection?: string
  /** tags the page filters by (their chips are drawn stronger) */
  activeTags?: string[]
}>()
const emit = defineEmits<{
  pickSection: [section: string]
  moveView: [name: string, section: string]
}>()

const { t } = useI18n()
const query = ref('')
const sectionPick = ref(props.initialSection || '')
const searchInput = ref<HTMLInputElement | null>(null)
const draggingView = ref('')
const dragOver = ref('')

watch(() => props.initialSection, (s) => {
  sectionPick.value = s || ''
})

function pickSection(key: string) {
  sectionPick.value = key
  emit('pickSection', key === PROJECT_KEY ? '' : key)
}

function sectionLabel(name: string) {
  return name === 'unsorted' ? t('sections.unsorted') : name
}

const moveOptions = computed(() => [
  ...props.sections.filter((s) => s.name !== 'unsorted').map((s) => ({ value: s.name, label: s.name })),
  { value: '', label: t('views.project_level') },
])

const sectionChips = computed(() => {
  const counts = new Map<string, number>()
  for (const v of props.views) {
    const k = v.in_section || PROJECT_KEY
    counts.set(k, (counts.get(k) ?? 0) + 1)
  }
  const out: { key: string; label: string; count: number }[] = []
  for (const s of props.sections) {
    if (s.name === 'unsorted') continue
    const n = counts.get(s.name) ?? 0
    if (n > 0 || draggingView.value) out.push({ key: s.name, label: sectionLabel(s.name), count: n })
  }
  const projCount = counts.get(PROJECT_KEY) ?? 0
  if (projCount > 0 || draggingView.value) {
    out.push({ key: PROJECT_KEY, label: t('views.project_level'), count: projCount })
  }
  return out
})

const jobCountBySection = computed(() => {
  const m = new Map<string, number>()
  for (const j of props.jobs) {
    const k = j.section || 'unsorted'
    m.set(k, (m.get(k) ?? 0) + 1)
  }
  return m
})

const groups = computed(() => {
  const terms = query.value.trim().toLowerCase().split(/\s+/).filter(Boolean)
  const matches = props.views.filter((v) => {
    const secKey = v.in_section || PROJECT_KEY
    if (sectionPick.value && secKey !== sectionPick.value) return false
    if (!terms.length) return true
    const hay = `${v.title ?? ''}\n${v.name}\n${v.in_section ?? ''}`.toLowerCase()
    return terms.every((term) => hay.includes(term))
  })

  const order = props.sections.map((s) => s.name)
  const by = new Map<string, ViewSummary[]>()
  for (const v of matches) {
    const k = v.in_section || ''
    by.set(k, [...(by.get(k) ?? []), v])
  }

  return [...by.entries()]
    .sort(([a], [b]) => (a === '' ? 1 : b === '' ? -1 : order.indexOf(a) - order.indexOf(b)))
    .map(([k, vs]) => ({
      key: k || PROJECT_KEY,
      section: k,
      label: k ? sectionLabel(k) : t('views.project_level'),
      jobCount: k ? (jobCountBySection.value.get(k) ?? 0) : 0,
      views: vs,
    }))
})

function onDragStart(name: string, e: DragEvent) {
  draggingView.value = name
  e.dataTransfer?.setData('application/x-runq-view', name)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}

function onDropChip(key: string) {
  const name = draggingView.value
  draggingView.value = ''
  dragOver.value = ''
  if (!name) return
  emit('moveView', name, key === PROJECT_KEY ? 'unsorted' : key)
}

function onKey(e: KeyboardEvent) {
  if (e.metaKey || e.ctrlKey || e.altKey || e.key !== '/') return
  const el = e.target as HTMLElement | null
  if (el && (el.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(el.tagName))) return
  e.preventDefault()
  searchInput.value?.focus()
}
onMounted(() => window.addEventListener('keydown', onKey))
onBeforeUnmount(() => window.removeEventListener('keydown', onKey))
</script>

<style scoped>
.catalog-toolbar {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 12px;
}
.search-box {
  flex: 1;
  max-width: 520px;
  display: flex;
  align-items: center;
  gap: 8px;
  height: 36px;
  padding: 0 10px;
  border-radius: var(--radius);
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
  background: rgb(var(--v-theme-surface));
}
.search-box:focus-within {
  border-color: rgb(var(--v-theme-primary));
}
.search-icon { color: rgb(var(--v-theme-on-surface-variant)); flex: none; }
.search-input {
  flex: 1;
  min-width: 0;
  border: none;
  outline: none;
  background: transparent;
  color: rgb(var(--v-theme-on-surface));
  font-size: var(--fs-base);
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
.section-pills {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  margin-bottom: 18px;
}
.pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 4px 10px;
  border-radius: var(--radius);
  font-size: var(--fs-meta);
  color: rgb(var(--v-theme-on-surface-variant));
  background: rgb(var(--v-theme-surface));
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
  cursor: pointer;
  transition: var(--transition);
}
.pill:hover {
  color: rgb(var(--v-theme-on-surface));
  border-color: rgb(var(--v-theme-on-surface), 0.3);
}
.pill.on {
  color: rgb(var(--v-theme-primary));
  background: rgb(var(--v-theme-primary), 0.1);
  border-color: rgb(var(--v-theme-primary), 0.45);
  font-weight: 500;
}
.section-pills.dragging .pill.target {
  border-color: rgb(var(--v-theme-primary), 0.45);
}
.pill.target.over {
  background: rgb(var(--v-theme-primary), 0.16);
  border-color: rgb(var(--v-theme-primary));
  color: rgb(var(--v-theme-primary));
}
.pill-n {
  font-size: var(--fs-micro);
  font-variant-numeric: tabular-nums;
  opacity: 0.8;
}
.drag-hint {
  font-size: var(--fs-meta);
  color: rgb(var(--v-theme-primary));
  margin-left: 6px;
}
.catalog-group {
  margin-bottom: 20px;
}
.group-head {
  display: flex;
  align-items: baseline;
  gap: 8px;
  padding: 0 4px 6px;
}
.group-title {
  font-size: var(--fs-base);
  font-weight: 500;
  color: rgb(var(--v-theme-on-surface));
}
.group-count {
  font-size: var(--fs-micro);
  font-variant-numeric: tabular-nums;
  color: rgb(var(--v-theme-on-surface-variant));
}
.group-jobs-link {
  margin-left: auto;
  font-size: var(--fs-meta);
  color: rgb(var(--v-theme-on-surface-variant));
  text-decoration: none;
}
.group-jobs-link:hover {
  color: rgb(var(--v-theme-primary));
  text-decoration: underline;
}
.catalog-row {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: var(--row-h);
  padding: 7px var(--row-pad-x);
  border-top: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
}
.catalog-row:first-child { border-top: none; }
.catalog-row:hover { background: rgb(var(--v-theme-on-surface), 0.03); }
.catalog-row[draggable='true'] { cursor: grab; }
.row-main {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: baseline;
  gap: 10px;
  text-decoration: none;
  color: inherit;
}
.vc-icon {
  color: rgb(var(--v-theme-primary));
  flex: none;
  align-self: center;
}
.vc-body {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 10px;
}
.vc-title {
  font-size: var(--row-fs);
  line-height: 1.4;
  color: rgb(var(--v-theme-on-surface));
}
.row-main:hover .vc-title {
  color: rgb(var(--v-theme-primary));
}
.vc-slug {
  font-family: var(--font-mono);
  font-size: var(--fs-micro);
  color: rgb(var(--v-theme-on-surface-variant));
  background: none;
  padding: 0;
}
.vc-tail {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: none;
}
.move-btn {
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
  transition: opacity var(--dur-fast) ease;
}
.catalog-row:hover .move-btn,
.move-btn:focus-visible {
  opacity: 1;
}
.move-btn:hover {
  background: rgb(var(--v-theme-on-surface), 0.07);
  color: rgb(var(--v-theme-on-surface));
}
.vc-time {
  font-size: var(--fs-meta);
  color: rgb(var(--v-theme-on-surface-variant));
  white-space: nowrap;
  min-width: 56px;
  text-align: right;
}
.empty {
  color: rgb(var(--v-theme-on-surface-variant));
  padding: 24px 4px;
}
</style>
