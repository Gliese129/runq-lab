<template>
  <div class="proj-tree" role="navigation" :aria-label="project">
    <!-- Mode 1: Experiments + Sections -->
    <div class="tree-head" :class="{ active: expsActive && !activeSection }">
      <button
        v-if="sections.length"
        type="button"
        class="tree-Caret"
        :aria-expanded="expsOpen"
        :aria-label="t('project.tab_experiments')"
        @click.stop="expsOpen = !expsOpen"
      >
        <v-icon size="13">{{ expsOpen ? 'mdi-chevron-down' : 'mdi-chevron-right' }}</v-icon>
      </button>
      <span v-else class="tree-Caret-spacer" />
      <router-link class="tree-link" :to="{ name: 'project', params: { project } }">
        <v-icon size="14" class="tree-icon">mdi-format-list-bulleted</v-icon>
        <span class="tree-label">{{ t('project.tab_experiments') }}</span>
        <span class="tree-count">{{ activeJobs.length || jobCount }}</span>
      </router-link>
    </div>

    <div v-if="expsOpen && sections.length" class="tree-children">
      <router-link
        v-for="s in sections"
        :key="s.name"
        class="tree-sub"
        :class="{ on: expsActive && activeSection === s.name }"
        :to="{ name: 'project', params: { project }, query: { section: s.name } }"
        :title="sectionLabel(s.name)"
      >
        <StatusDot v-if="sectionState.get(s.name)" :status="sectionState.get(s.name)!" kind="job" :size="6" :still="sectionState.get(s.name) !== 'running'" />
        <span v-else class="sub-bullet" />
        <span class="sub-name">{{ sectionLabel(s.name) }}</span>
        <span class="tree-count">{{ s.jobs }}</span>
      </router-link>
    </div>

    <!-- Mode 2: Views grouped by section -->
    <div class="tree-head" :class="{ active: viewsCatalogActive }">
      <button
        v-if="views.length"
        type="button"
        class="tree-Caret"
        :aria-expanded="viewsOpen"
        :aria-label="t('project.tab_views')"
        @click.stop="viewsOpen = !viewsOpen"
      >
        <v-icon size="13">{{ viewsOpen ? 'mdi-chevron-down' : 'mdi-chevron-right' }}</v-icon>
      </button>
      <span v-else class="tree-Caret-spacer" />
      <router-link class="tree-link" :to="{ name: 'project', params: { project }, query: { tab: 'views' } }">
        <v-icon size="14" class="tree-icon">mdi-table-eye</v-icon>
        <span class="tree-label">{{ t('project.tab_views') }}</span>
        <span class="tree-count">{{ views.length }}</span>
      </router-link>
    </div>

    <div v-if="viewsOpen && views.length" class="tree-children tree-views">
      <div v-if="views.length > 6" class="tree-filter-wrap">
        <v-icon size="12" class="filter-icon">mdi-magnify</v-icon>
        <input
          v-model="viewFilter"
          type="text"
          class="tree-filter"
          :placeholder="t('settings.log_keyword')"
          :aria-label="t('views.search_placeholder')"
          @keydown.esc="viewFilter = ''"
        >
        <button v-if="viewFilter" type="button" class="filter-clear" :aria-label="t('common.close')" @click="viewFilter = ''">
          <v-icon size="12">mdi-close</v-icon>
        </button>
      </div>

      <template v-for="g in viewGroups" :key="g.key">
        <router-link
          v-if="g.section"
          class="view-group-label link"
          :to="{ name: 'project', params: { project }, query: { section: g.section } }"
        >{{ g.label }}</router-link>
        <div v-else class="view-group-label">{{ g.label }}</div>

        <router-link
          v-for="v in g.views"
          :key="v.name"
          class="tree-view-item"
          :class="{ on: activeViewName === v.name }"
          :aria-current="activeViewName === v.name ? 'page' : undefined"
          :title="`${v.title || v.name} (${v.name})`"
          :to="{ name: 'view', params: { project, name: v.name } }"
        ><span class="view-text">{{ v.title || v.name }}</span></router-link>
      </template>

      <div v-if="!viewGroups.length" class="tree-empty">{{ t('views.empty_filter') }}</div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useSectionsQuery } from '@/queries/useDraftQueries'
import { useViewsQuery } from '@/queries/useViewQueries'
import { useJobsListQuery } from '@/queries/useJobQueries'
import StatusDot from './StatusDot.vue'
import { sectionDots } from '@/utils/sectionDots'

const props = defineProps<{ project: string; jobCount: number }>()
const { t } = useI18n()
const route = useRoute()

const sectionsQuery = useSectionsQuery(() => props.project)
const viewsQuery = useViewsQuery(() => props.project)
const jobsQuery = useJobsListQuery()

const sections = computed(() => sectionsQuery.data.value ?? [])
const views = computed(() => (Array.isArray(viewsQuery.data.value) ? viewsQuery.data.value : []))
const activeJobs = computed(() =>
  (jobsQuery.data.value ?? []).filter((j) => !j.archived && j.project === props.project),
)

const inViewsContext = computed(
  () => route.name === 'view' || (route.name === 'project' && route.query.tab === 'views'),
)
const expsActive = computed(
  () => (route.name === 'project' && route.query.tab !== 'views') || route.name === 'job-detail' || route.name === 'task-detail',
)
const viewsCatalogActive = computed(
  () => route.name === 'project' && route.query.tab === 'views',
)
const activeSection = computed(() =>
  route.name === 'project' && typeof route.query.section === 'string' ? route.query.section : '',
)
const activeViewName = computed(() =>
  route.name === 'view' ? String(route.params.name ?? '') : '',
)

const expsOpen = ref(!inViewsContext.value)
const viewsOpen = ref(inViewsContext.value)
const viewFilter = ref('')

watch(
  () => [props.project, inViewsContext.value] as const,
  ([, isViews], prev) => {
    if (!prev || prev[0] !== props.project) viewFilter.value = ''
    expsOpen.value = !isViews
    viewsOpen.value = isViews
  },
)

function sectionLabel(name: string) {
  return name === 'unsorted' ? t('sections.unsorted') : name
}

// Per-section highest-priority attention state for micro-dot hints
// blue while one of a section's experiments runs, red when one failed
const sectionState = computed(() => sectionDots(activeJobs.value))

const viewGroups = computed(() => {
  const q = viewFilter.value.trim().toLowerCase()
  const filtered = q
    ? views.value.filter((v) =>
        [v.title, v.name, v.in_section].some((s) => (s ?? '').toLowerCase().includes(q)),
      )
    : views.value
  const order = sections.value.map((s) => s.name)
  const by = new Map<string, typeof filtered>()
  for (const v of filtered) {
    const k = v.in_section || ''
    by.set(k, [...(by.get(k) ?? []), v])
  }
  return [...by.entries()]
    .sort(([a], [b]) => (a === '' ? 1 : b === '' ? -1 : order.indexOf(a) - order.indexOf(b)))
    .map(([k, vs]) => ({
      key: k || '_project',
      section: k,
      label: k ? sectionLabel(k) : t('views.project_level'),
      views: vs,
    }))
})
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
