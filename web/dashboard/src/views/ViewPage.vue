<template>
  <div class="view-page">
    <div class="view-main">
      <!-- Shown only when the global sidebar is collapsed or on mobile;
           otherwise the global left drawer expands this project's views. -->
      <div v-if="showInlineSwitcher && views.length" class="view-select">
        <router-link class="rail-project" :to="{ name: 'project', params: { project }, query: { tab: 'views' } }">
          <ProjectDot :project="project" :size="10" /><span class="text-truncate">{{ project }} · {{ t('project.tab_views') }}</span>
        </router-link>
        <v-select
          :model-value="name" :items="views" item-title="title" item-value="name" :label="t('views.title')"
          density="compact" variant="outlined" hide-details class="switcher-select"
          @update:model-value="(v: string) => router.push({ name: 'view', params: { project, name: v } })"
        />
      </div>

      <header class="view-header">
        <div class="min-w-0 flex-grow-1">
          <h1 class="view-title">{{ title }} <TagChips :tags="tags" class="ml-1" /></h1>
          <div class="view-meta">
            <code>{{ name }}</code>
            <ViewExperiments
              :project="project" :selected="selected" :tables="tables" :sources="result?.sources" :empty="compared.empty"
              @add="add" @remove="remove"
            />
            <span v-for="e in result?.extra ?? []" :key="e.name" class="extra">{{ e.name }}<template v-if="e.agg">[{{ e.agg }}]</template> = {{ e.text }}</span>
          </div>
        </div>
        <ViewActions
          v-if="selected.length" :project="project" :name="name" :charts="result?.charts" :locked-charts="compared.hiddenCharts"
          :export-text="exportText" :filename="name"
        />
      </header>

      <!-- No tables yet: the view's shape, faded -->
      <ViewSkeleton v-if="!savedQuery.data.value && savedQuery.isLoading.value" />
      <ViewSkeleton
        v-else-if="!selected.length"
        :message="inSection && !sectionCount ? t('views.empty_section', { section: inSection }) : t('views.empty_pick')"
      />
      <ViewPanel v-else :key="name + selected.join(',')" class="mt-5" :project="project" :name="name" :jobs="selected" intersect bare>
        <template #custom="{ result: shown }">
          <CustomView :project="project" :name="name" :result="shown" />
        </template>
        <template #charts="{ result: shown, hidden }">
          <ViewCharts :project="project" :name="name" :result="shown" :jobs="selected" :hidden="hidden" />
        </template>
      </ViewPanel>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { useDisplay } from 'vuetify'
import ProjectDot from '@/components/ProjectDot.vue'
import TagChips from '@/components/TagChips.vue'
import ViewPanel from '@/components/views/ViewPanel.vue'
import ViewCharts from '@/components/views/ViewCharts.vue'
import CustomView from '@/components/views/CustomView.vue'
import ViewActions from '@/components/views/ViewActions.vue'
import ViewExperiments from '@/components/views/ViewExperiments.vue'
import ViewSkeleton from '@/components/views/ViewSkeleton.vue'
import { useSidebarState } from '@/composables/useSidebarState'
import { intersectColumns } from '@/components/views/viewCompare'
import { viewsApi } from '@/apis/views'
import { useSavedViewQuery, useViewRenderQuery, useViewsQuery } from '@/queries/useViewQueries'
import { useTablesQuery } from '@/queries/useTableQueries'

const props = defineProps<{ project: string; name: string }>()
const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const { mobile } = useDisplay()
const { collapsed: sidebarCollapsed } = useSidebarState()
const showInlineSwitcher = computed(() => mobile.value || sidebarCollapsed.value)

const viewsQuery = useViewsQuery(() => props.project)
const savedQuery = useSavedViewQuery(() => props.project, () => props.name)
const tablesQuery = useTablesQuery(() => props.project)

const views = computed(() => (viewsQuery.data.value ?? []).map((v) => ({ ...v, title: v.title || v.name })))
const tables = computed(() => tablesQuery.data.value ?? [])
const inSection = computed(() => savedQuery.data.value?.in_section ?? views.value.find((v) => v.name === props.name)?.in_section ?? '')
const sectionCount = computed(() => savedQuery.data.value?.default_jobs?.length ?? 0)

// Selection: ?jobs=a,b in the URL; else, for a view filed under a section,
// that section's tables (fresh each time, so new ones join); else last
// time's choice for this view (none chosen is a choice too), else the
// view's explicit job list. Note-pattern selectors are not used.
const storeKey = () => `runq-view-jobs:${props.project}/${props.name}`
const selected = ref<string[]>([])
const urlJobs = () => String(route.query.jobs ?? '')
function initial(): string[] {
  const q = urlJobs().split(',').filter(Boolean)
  if (q.length) return q
  const v = savedQuery.data.value
  if (v?.in_section) return v.default_jobs ?? []
  try {
    const saved = JSON.parse(localStorage.getItem(storeKey()) ?? 'null')
    if (Array.isArray(saved)) return saved.map(String)
  } catch { /* private mode */ }
  const jobs = savedQuery.data.value?.spec.jobs
  return Array.isArray(jobs) ? jobs.map(String) : []
}
watch(() => [props.name, savedQuery.data.value] as const, () => { selected.value = initial() }, { immediate: true })
// A link or back/forward that changes ?jobs on this view picks again.
watch(urlJobs, (jobs) => { if (jobs !== selected.value.join(',')) selected.value = initial() })
watch(selected, (ids) => {
  const v = savedQuery.data.value
  if (v?.in_section) {
    // Only a change from the section's own set goes in the URL; the default
    // stays implicit so it keeps following the section.
    const same = ids.join(',') === (v.default_jobs ?? []).join(',')
    router.replace({ query: { ...route.query, jobs: same ? undefined : ids.join(',') } })
    return
  }
  try { localStorage.setItem(storeKey(), JSON.stringify(ids)) } catch { /* private mode */ }
  router.replace({ query: { ...route.query, jobs: ids.length ? ids.join(',') : undefined } })
})
function add(id: string) { selected.value = [...selected.value, id] }
function remove(id: string) { selected.value = selected.value.filter((x) => x !== id) }

// The header reads the same render the panel shows (one cached query):
// each table's data age, and which charts cannot show.
const renderQuery = useViewRenderQuery(() => props.project, () => props.name, selected, () => selected.value.length > 0)
const result = computed(() => (selected.value.length ? renderQuery.data.value : undefined))
const compared = computed(() => (result.value
  ? intersectColumns(result.value, selected.value)
  : { empty: [] as string[], hiddenCharts: [] as number[] }))
const title = computed(() => result.value?.title || views.value.find((v) => v.name === props.name)?.title || props.name)
const tags = computed(() => views.value.find((v) => v.name === props.name)?.tags ?? result.value?.tags ?? [])
const exportText = (format: 'latex' | 'markdown' | 'csv') => viewsApi.exportText(props.project, props.name, format, { jobs: selected.value })
</script>

<style scoped>
.view-page { min-width: 0; }
.view-main { min-width: 0; }
.view-select {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px;
  margin-bottom: 16px;
}
.switcher-select {
  max-width: 420px;
  min-width: 220px;
}
.rail-project {
  display: inline-flex; align-items: center; gap: 8px; font-size: var(--fs-base); font-weight: 500; text-decoration: none;
  color: rgb(var(--v-theme-on-surface)); min-width: 0;
}
.rail-project:hover { text-decoration: underline; }
.view-header { display: flex; align-items: flex-start; gap: 16px; margin-bottom: 14px; }
.view-title { font-size: var(--fs-title); font-weight: 500; line-height: 1.35; margin: 0; }
.view-meta { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 14px; margin-top: 6px; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.view-meta code { font-family: var(--font-mono); background: none; padding: 0; }
.view-meta .extra { color: rgb(var(--v-theme-on-surface)); }
.min-w-0 { min-width: 0; }
@media (max-width: 959px) {
  .view-header { flex-wrap: wrap; }
  .switcher-select { flex: 1; max-width: none; }
}
</style>
