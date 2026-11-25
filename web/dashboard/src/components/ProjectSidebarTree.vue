<template>
  <!-- The active project as one tree, a branch per section: its experiment
       count and dot (blue running, red failed), and — opened with the caret —
       its views. A section opens its page (views on top, experiments below);
       the section being looked at, or the one the open view or experiment
       belongs to, opens by itself. Views filed under no section form the
       last group. -->
  <div class="proj-tree" role="navigation" :aria-label="project">
    <template v-for="s in branches" :key="s.key">
      <div class="tree-head" :class="{ active: s.section && activeSection === s.section && route.name === 'project' }">
        <button
          v-if="s.views.length"
          type="button"
          class="tree-Caret"
          :aria-expanded="isOpen(s.key)"
          :aria-label="s.label"
          @click.stop="toggle(s.key)"
        >
          <v-icon size="13">{{ isOpen(s.key) ? 'mdi-chevron-down' : 'mdi-chevron-right' }}</v-icon>
        </button>
        <span v-else class="tree-Caret-spacer" />
        <router-link
          v-if="s.section"
          class="tree-link"
          :to="{ name: 'project', params: { project }, query: { section: s.section } }"
          :title="s.label"
        >
          <StatusDot v-if="sectionState.get(s.section)" :status="sectionState.get(s.section)!" kind="job" :size="6" :still="sectionState.get(s.section) !== 'running'" />
          <span v-else class="sub-bullet" />
          <span class="tree-label">{{ s.label }}</span>
          <span class="tree-count">{{ s.jobs }}</span>
        </router-link>
        <button v-else type="button" class="tree-link plain" @click="toggle(s.key)">
          <v-icon size="13" class="tree-icon">mdi-table-eye</v-icon>
          <span class="tree-label">{{ s.label }}</span>
          <span class="tree-count">{{ s.views.length }}</span>
        </button>
      </div>
      <div v-if="isOpen(s.key) && s.views.length" class="tree-children">
        <router-link
          v-for="v in s.views"
          :key="v.name"
          class="tree-view-item"
          :class="{ on: activeViewName === v.name }"
          :aria-current="activeViewName === v.name ? 'page' : undefined"
          :title="`${v.title || v.name} (${v.name})`"
          :to="{ name: 'view', params: { project, name: v.name } }"
        ><span class="view-text">{{ v.title || v.name }}</span></router-link>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useSectionsQuery } from '@/queries/useDraftQueries'
import { useViewsQuery } from '@/queries/useViewQueries'
import { useJobsListQuery } from '@/queries/useJobQueries'
import type { ViewSummary } from '@/types/views'
import StatusDot from './StatusDot.vue'
import { sectionDots } from '@/utils/sectionDots'

const PROJECT_KEY = '_project'

const props = defineProps<{ project: string; jobCount: number }>()
const { t } = useI18n()
const route = useRoute()

const sectionsQuery = useSectionsQuery(() => props.project)
const viewsQuery = useViewsQuery(() => props.project)
const jobsQuery = useJobsListQuery()

const sections = computed(() => sectionsQuery.data.value ?? [])
const views = computed<ViewSummary[]>(() => (Array.isArray(viewsQuery.data.value) ? viewsQuery.data.value : []))
const activeJobs = computed(() =>
  (jobsQuery.data.value ?? []).filter((j) => !j.archived && j.project === props.project),
)

function sectionLabel(name: string) {
  return name === 'unsorted' ? t('sections.unsorted') : name
}

// blue while one of a section's experiments runs, red when one failed
const sectionState = computed(() => sectionDots(activeJobs.value))

/** A branch per section (in the project's order), then the views filed
 *  under no section. */
const branches = computed(() => {
  const by = new Map<string, ViewSummary[]>()
  for (const v of views.value) {
    const k = v.in_section || PROJECT_KEY
    by.set(k, [...(by.get(k) ?? []), v])
  }
  const out = sections.value.map((s) => ({
    key: s.name, section: s.name, label: sectionLabel(s.name), jobs: s.jobs, views: by.get(s.name) ?? [],
  }))
  const loose = by.get(PROJECT_KEY) ?? []
  if (loose.length) out.push({ key: PROJECT_KEY, section: '', label: t('views.project_level_group'), jobs: 0, views: loose })
  return out
})

const activeViewName = computed(() => (route.name === 'view' ? String(route.params.name ?? '') : ''))
/** The section being looked at: the section page's, the open view's, or the
 *  open experiment's. */
const activeSection = computed(() => {
  if (route.name === 'project') return typeof route.query.section === 'string' ? route.query.section : ''
  if (route.name === 'view') {
    const v = views.value.find((x) => x.name === activeViewName.value)
    return v ? (v.in_section || PROJECT_KEY) : ''
  }
  if (route.params.jobId) {
    const j = activeJobs.value.find((x) => x.id === route.params.jobId)
    return j ? (j.section || 'unsorted') : ''
  }
  return ''
})

// Opened by hand, plus the active one (opened again whenever it changes).
const opened = ref(new Set<string>())
watch([() => props.project, activeSection], ([p], prev) => {
  if (!prev || prev[0] !== p) opened.value = new Set()
  if (activeSection.value) opened.value = new Set([...opened.value, activeSection.value])
}, { immediate: true })
const isOpen = (key: string) => opened.value.has(key)
function toggle(key: string) {
  const next = new Set(opened.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  opened.value = next
}
</script>

<style scoped>
.proj-tree {
  margin: 2px 0 8px 14px;
  padding-left: 8px;
  border-left: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
}
.tree-head {
  display: flex;
  align-items: center;
  min-height: 28px;
  border-radius: var(--radius);
  color: rgb(var(--v-theme-on-surface-variant));
}
.tree-head:hover {
  background: rgb(var(--v-theme-on-surface), 0.05);
  color: rgb(var(--v-theme-on-surface));
}
.tree-head.active {
  background: rgb(var(--v-theme-primary), 0.1);
  color: rgb(var(--v-theme-primary));
  font-weight: 500;
}
.tree-Caret {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 24px;
  flex: none;
  background: none;
  border: none;
  padding: 0;
  cursor: pointer;
  color: inherit;
  opacity: 0.75;
}
.tree-Caret:hover { opacity: 1; }
.tree-Caret-spacer { width: 20px; flex: none; }
.tree-link {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 3px 8px 3px 0;
  text-decoration: none;
  color: inherit;
  font-size: var(--fs-meta);
}
.tree-icon { opacity: 0.85; flex: none; }
.tree-link.plain { background: none; border: none; cursor: pointer; text-align: left; font: inherit; font-size: var(--fs-meta); }
.tree-link .sub-bullet, .tree-link .status-dot { margin-right: 0; }
.tree-label { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tree-count {
  font-size: var(--fs-micro);
  font-variant-numeric: tabular-nums;
  color: rgb(var(--v-theme-on-surface-variant));
  flex: none;
}
.tree-children {
  padding: 2px 0 4px 12px;
}
.tree-sub {
  display: flex;
  align-items: center;
  gap: 6px;
  min-height: 25px;
  padding: 2px 8px;
  border-radius: var(--radius-sm);
  text-decoration: none;
  font-size: var(--fs-meta);
  color: rgb(var(--v-theme-on-surface-variant));
}
.tree-sub:hover {
  background: rgb(var(--v-theme-on-surface), 0.05);
  color: rgb(var(--v-theme-on-surface));
}
.tree-sub.on {
  background: rgb(var(--v-theme-primary), 0.12);
  color: rgb(var(--v-theme-primary));
  font-weight: 500;
}
.sub-bullet {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: rgb(var(--v-theme-outline-variant));
  flex: none;
}
.sub-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tree-filter-wrap {
  position: relative;
  display: flex;
  align-items: center;
  margin: 2px 4px 6px 2px;
  padding: 2px 6px;
  border-radius: var(--radius-sm);
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
  background: rgb(var(--v-theme-background), 0.5);
}
.filter-icon { color: rgb(var(--v-theme-on-surface-variant)); margin-right: 4px; flex: none; }
.tree-filter {
  flex: 1;
  min-width: 0;
  border: none;
  outline: none;
  background: transparent;
  color: rgb(var(--v-theme-on-surface));
  font-size: var(--fs-micro);
  line-height: 1.4;
}
.filter-clear {
  display: inline-flex;
  align-items: center;
  background: none;
  border: none;
  padding: 0;
  cursor: pointer;
  color: rgb(var(--v-theme-on-surface-variant));
}
.view-group-label {
  display: block;
  font-size: var(--fs-micro);
  font-weight: 500;
  color: rgb(var(--v-theme-on-surface-variant));
  padding: 8px 6px 2px;
  text-decoration: none;
}
.view-group-label.link:hover {
  color: rgb(var(--v-theme-on-surface));
  text-decoration: underline;
}
.tree-view-item {
  display: block;
  font-size: var(--fs-micro);
  line-height: 1.35;
  padding: 4px 6px;
  margin-bottom: 1px;
  border-radius: var(--radius-sm);
  text-decoration: none;
  color: rgb(var(--v-theme-on-surface-variant));
}
.tree-view-item:hover {
  background: rgb(var(--v-theme-on-surface), 0.05);
  color: rgb(var(--v-theme-on-surface));
}
.tree-view-item.on {
  background: rgb(var(--v-theme-primary), 0.12);
  color: rgb(var(--v-theme-primary));
  font-weight: 500;
}
.view-text { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
.tree-empty {
  padding: 6px;
  font-size: var(--fs-micro);
  color: rgb(var(--v-theme-on-surface-variant));
}
</style>
