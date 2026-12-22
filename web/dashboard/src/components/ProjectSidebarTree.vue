<template>
  <!-- The active project as one tree, a branch per section: its flow
       count and dot (blue running, red failed), and — opened with the caret —
       its views and then its flows, the ones that moved last. A section opens its page (views on top, flows below);
       the section being looked at, or the one the open view, graph or
       table belongs to, opens by itself. Views filed under no section form the
       last group. -->
  <div class="proj-tree" role="navigation" :aria-label="project">
    <template v-for="s in branches" :key="s.key">
      <div class="tree-head" :class="{ active: s.section && activeSection === s.section && route.name === 'project' }">
        <button
          v-if="s.views.length || s.items.length"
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
          <span class="tree-count">{{ s.flows }}</span>
        </router-link>
        <button v-else type="button" class="tree-link plain" @click="toggle(s.key)">
          <v-icon size="13" class="tree-icon">mdi-table-eye</v-icon>
          <span class="tree-label">{{ s.label }}</span>
          <span class="tree-count">{{ s.views.length }}</span>
        </button>
      </div>
      <div v-if="isOpen(s.key) && (s.views.length || s.items.length)" class="tree-children">
        <router-link
          v-for="v in s.views"
          :key="v.name"
          class="tree-view-item"
          :class="{ on: activeViewName === v.name }"
          :aria-current="activeViewName === v.name ? 'page' : undefined"
          :title="`${v.title || v.name} (${v.name})`"
          :to="{ name: 'view', params: { project, name: v.name } }"
        ><v-icon size="12" class="tree-icon">mdi-table-eye</v-icon><span class="view-text">{{ v.title || v.name }}</span></router-link>
        <router-link
          v-for="f in s.items.slice(0, FLOWS)"
          :key="f.key"
          class="tree-view-item"
          :class="{ on: activeFlow === f.key }"
          :aria-current="activeFlow === f.key ? 'page' : undefined"
          :title="f.flow"
          :to="{ name: 'flow-run', params: { project, flowRunId: f.latest.id } }"
        ><StatusDot :status="f.latest.status" kind="job" :size="6" still class="tree-dot" /><span class="view-text">{{ f.flow }}</span></router-link>
        <router-link v-if="s.items.length > FLOWS" class="tree-view-item more" :to="{ name: 'project', params: { project }, query: { section: s.section } }">{{ t('project.more_flows', { n: s.items.length - FLOWS }) }}</router-link>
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
import { useFlowRunQuery, useFlowRunsQuery } from '@/queries/useFlowRunQueries'
import { useTableQuery } from '@/queries/useTableQueries'
import { flowsOf } from '@/utils/flows'
import type { ViewSummary } from '@/types/views'
import StatusDot from './StatusDot.vue'
import { sectionDots } from '@/utils/sectionDots'

const PROJECT_KEY = '_project'
/** Flows named under a section; the rest are on its page. */
const FLOWS = 6

const props = defineProps<{ project: string }>()
const { t } = useI18n()
const route = useRoute()

const sectionsQuery = useSectionsQuery(() => props.project)
const viewsQuery = useViewsQuery(() => props.project)
const runsQuery = useFlowRunsQuery()
const openRun = useFlowRunQuery(() => String(route.params.flowRunId ?? ''))
const openTable = useTableQuery(() => String(route.params.tableId ?? ''))

const sections = computed(() => sectionsQuery.data.value ?? [])
const views = computed<ViewSummary[]>(() => (Array.isArray(viewsQuery.data.value) ? viewsQuery.data.value : []))
// a flow's state is its latest run's
const flows = computed(() => flowsOf((runsQuery.data.value ?? []).filter((f) => f.project === props.project), []))
const latestRuns = computed(() => flows.value.map((f) => f.latest))

function sectionLabel(name: string) {
  return name === 'unsorted' ? t('sections.unsorted') : name
}

// blue while one of a section's flows runs, red when one failed
const sectionState = computed(() => sectionDots(latestRuns.value))

/** A branch per section (in the project's order), then the views filed
 *  under no section. */
const branches = computed(() => {
  const by = new Map<string, ViewSummary[]>()
  for (const v of views.value) {
    const k = v.in_section || PROJECT_KEY
    by.set(k, [...(by.get(k) ?? []), v])
  }
  const out = sections.value.map((s) => ({
    key: s.name, section: s.name, label: sectionLabel(s.name), flows: s.flows, views: by.get(s.name) ?? [], items: flows.value.filter((f) => f.section === s.name),
  }))
  const loose = by.get(PROJECT_KEY) ?? []
  if (loose.length) out.push({ key: PROJECT_KEY, section: '', label: t('views.project_level_group'), flows: 0, views: loose, items: [] })
  return out
})

const activeFlow = computed(() => {
  const f = route.name === 'flow-run' ? openRun.data.value?.flow_run : undefined
  return f ? `${f.project}\n${f.section}\n${f.flow}` : ''
})
const activeViewName = computed(() => (route.name === 'view' ? String(route.params.name ?? '') : ''))
/** The section being looked at: the section page's, the open view's, or the
 *  open graph's or table's. */
const activeSection = computed(() => {
  if (route.name === 'project') return typeof route.query.section === 'string' ? route.query.section : ''
  if (route.name === 'view') {
    const v = views.value.find((x) => x.name === activeViewName.value)
    return v ? (v.in_section || PROJECT_KEY) : ''
  }
  if (route.name === 'flow-run') return openRun.data.value?.flow_run.section ?? ''
  if (route.name === 'table') return openTable.data.value?.section ?? ''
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
.sub-bullet {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: rgb(var(--v-theme-outline-variant));
  flex: none;
}
.tree-view-item {
  display: flex;
  align-items: baseline;
  gap: 6px;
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
.tree-view-item .tree-icon { align-self: flex-start; margin-top: 2px; }
.tree-dot { flex: none; margin: 0 3px; }
.more { padding-left: 24px; }
.view-text { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
</style>
