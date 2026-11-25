<template>
  <v-app>
    <v-navigation-drawer
      v-model="drawerOpen"
      :rail="collapsed"
      :permanent="!mobile"
      :temporary="mobile"
      color="surface"
      width="240"
      style="border-right: 0.5px solid rgb(var(--v-theme-outline-variant))"
    >
      <div class="d-flex align-center ga-2 pa-3" style="height: 56px">
        <router-link
          :to="{ name: 'overview' }"
          :aria-label="t('a11y.home')"
          class="text-decoration-none d-flex align-center ga-2"
        >
          <RunqLogo :size="28" variant="normal" />
          <span v-if="!collapsed" class="text-body-1 font-weight-bold text-on-surface">runq</span>
        </router-link>
      </div>

      <v-divider />

      <div class="pa-2">
        <v-list-item
          v-for="item in navItems"
          :key="item.name"
          :to="item.to"
          :active="isActive(item.name)"
          :title="collapsed ? '' : item.label"
          :aria-label="item.label"
          :prepend-icon="item.icon"
          density="compact"
          rounded="lg"
          class="mb-1"
          color="primary"
        />
      </div>

      <v-divider />

      <div class="pa-2 flex-grow-1 overflow-y-auto">
        <div
          v-if="!collapsed"
          class="text-caption text-on-surface-variant px-2 mb-1 d-flex align-center justify-space-between"
        >
          {{ t('overview.projects') }}
          <span class="d-flex">
            <v-btn
              icon
              size="x-small"
              variant="text"
              :aria-label="t('common.refresh')"
              :title="t('common.refresh')"
              @click="refreshShellData"
            >
              <v-icon size="12">mdi-refresh</v-icon>
            </v-btn>
          </span>
        </div>
        <v-tooltip v-else :text="t('overview.projects')" location="end">
          <template #activator="{ props: tp }">
            <div v-bind="tp" class="text-center mb-1">
              <v-icon size="16" color="on-surface-variant">mdi-folder-multiple-outline</v-icon>
            </div>
          </template>
        </v-tooltip>

        <!-- Active project expands its sections & views inline so switching
             studies or views is one click from anywhere in the project. -->
        <template v-if="!collapsed">
          <div v-for="proj in projects.visible" :key="proj.name">
            <v-list-item
              :to="{ name: 'project', params: { project: proj.name } }"
              :active="activeProject === proj.name && route.name === 'project' && route.query.tab !== 'views' && !route.query.section"
              :aria-label="proj.name"
              density="compact"
              rounded="lg"
              class="mb-1 project-row"
              :class="{ 'project-row--open': activeProject === proj.name }"
              color="primary"
              @click="projects.select(proj.name)"
            >
              <template #prepend>
                <div class="status-dot mr-2" :style="{ background: projectColor(proj.name) }" />
              </template>
              <v-list-item-title class="text-body-2" :title="proj.name">{{ middleEllipsis(proj.name, 22) }}</v-list-item-title>
              <template #append>
                <span class="proj-tail">
                  <span
                    v-if="projectActivity.get(proj.name)" class="proj-marker" :class="projectActivity.get(proj.name)"
                    :title="projectActivity.get(proj.name) === 'running' ? t('status.task.running') : t('job.marker_queued')"
                  />
                  <span
                    v-if="projectDrafts.get(proj.name)" class="proj-drafts"
                    :title="t('drafts.open', { n: projectDrafts.get(proj.name) })"
                  >{{ projectDrafts.get(proj.name) }}</span>
                  <span class="text-caption text-on-surface-variant">{{ proj.job_count }}</span>
                </span>
              </template>
            </v-list-item>

            <ProjectSidebarTree
              v-if="activeProject === proj.name"
              :project="proj.name"
              :job-count="proj.job_count"
            />
          </div>
        </template>

        <!-- Collapsed rail: just the dots. -->
        <template v-else>
          <v-list-item
            v-for="proj in projects.visible"
            :key="proj.name"
            :to="{ name: 'project', params: { project: proj.name } }"
            :active="activeProject === proj.name"
            :aria-label="proj.name"
            density="compact"
            rounded="lg"
            class="mb-1"
            color="primary"
            @click="projects.select(proj.name)"
          >
            <template #prepend>
              <div class="status-dot mr-2" :style="{ background: projectColor(proj.name) }" />
            </template>
          </v-list-item>
        </template>

        <div
          v-if="projects.visible.length === 0 && !projects.loading && !collapsed"
          class="text-caption text-on-surface-variant text-center pa-3"
        >
          {{ t('overview.no_projects') }}
        </div>
      </div>

      <template #append>
        <v-divider />
        <div class="pa-2">
          <!-- Same control shape as Dark mode / Collapse below — a
               v-list-item here had its own prepend spacer and icon nudge,
               so the footer trio never lined up. -->
          <v-btn
            block
            variant="text"
            density="comfortable"
            rounded="lg"
            class="nav-btn mb-1"
            :class="collapsed ? 'justify-center' : 'justify-start px-3'"
            prepend-icon="mdi-cog-outline"
            :color="isActive('settings') ? 'primary' : undefined"
            :aria-label="t('nav.settings')"
            :to="{ name: 'settings' }"
          >
            <span v-if="!collapsed" class="text-body-2">{{ t('nav.settings') }}</span>
          </v-btn>
          <v-btn
            block
            variant="text"
            density="comfortable"
            rounded="lg"
            class="nav-btn mb-1"
            :class="collapsed ? 'justify-center' : 'justify-start px-3'"
            :prepend-icon="
              settings.theme === 'dark' ? 'mdi-white-balance-sunny' : 'mdi-moon-waning-crescent'
            "
            :aria-label="settings.theme === 'dark' ? t('layout.light_mode') : t('layout.dark_mode')"
            @click="toggleTheme"
          >
            <span v-if="!collapsed" class="text-body-2">{{
              settings.theme === 'dark' ? t('layout.light_mode') : t('layout.dark_mode')
            }}</span>
          </v-btn>
          <v-btn
            v-if="!mobile"
            block
            variant="text"
            density="comfortable"
            rounded="lg"
            class="nav-btn mb-1"
            :class="collapsed ? 'justify-center' : 'justify-start px-3'"
            :prepend-icon="collapsed ? 'mdi-chevron-right' : 'mdi-chevron-left'"
            :aria-label="collapsed ? t('layout.expand_sidebar') : t('layout.collapse_sidebar')"
            @click="toggleCollapse"
          >
            <span v-if="!collapsed" class="text-body-2">{{ t('common.collapse') }}</span>
          </v-btn>
          <div class="d-flex align-center ga-2 px-3 py-1">
            <div
              class="status-dot"
              :class="conn.connected.value ? 'status-dot--completed' : 'status-dot--failed'"
            />
            <span v-if="!collapsed" class="text-caption text-on-surface-variant">
              {{ t(conn.statusKey.value) }}
            </span>
          </div>
        </div>
      </template>
    </v-navigation-drawer>

    <v-app-bar
      elevation="0"
      color="background"
      density="compact"
      style="border-bottom: 0.5px solid rgb(var(--v-theme-outline-variant))"
    >
      <v-btn
        v-if="mobile"
        icon
        size="small"
        variant="text"
        :aria-label="t('a11y.open_menu')"
        @click="drawerOpen = !drawerOpen"
      >
        <v-icon>mdi-menu</v-icon>
      </v-btn>
      <v-breadcrumbs
        v-if="breadcrumbs.length > 0"
        :items="breadcrumbs"
        density="compact"
        class="text-body-2 pa-0 ml-2 text-truncate"
      >
        <template #divider><v-icon size="12">mdi-chevron-right</v-icon></template>
      </v-breadcrumbs>
      <v-spacer />
      <button
        type="button"
        class="jump-trigger mr-2"
        :title="t('keys.jump')"
        :aria-label="t('keys.jump')"
        @click="keyboardLayer?.openJump()"
      >
        <v-icon size="14">mdi-magnify</v-icon>
        <span class="jump-trigger-text">{{ t('keys.jump_short') }}</span>
        <kbd class="jump-kbd">{{ jumpShortcut }}</kbd>
      </button>
      <v-chip
        v-if="config.caps.gpu_map && gpuTotal > 0"
        size="small"
        variant="tonal"
        :color="gpuFree > 0 ? 'success' : 'warning'"
        class="mr-2"
      >
        <v-icon start size="14">mdi-memory</v-icon>
        {{ gpuFree }}/{{ gpuTotal }}
      </v-chip>
    </v-app-bar>

    <v-main>
      <!-- RQ-74: reconnect mode — the page never silently dies. Cached data
           stays visible underneath; this banner says why nothing updates
           and disappears on its own when the health probe reconnects. -->
      <v-expand-transition>
        <div
          v-if="!conn.connected.value"
          class="reconnect-banner d-flex align-center ga-2 px-4 py-2"
        >
          <span class="text-body-2">{{ t('statusbar.offline_banner', { time: new Date(conn.lastSuccessAt.value).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) }) }}</span>
          <code v-if="conn.daemonDown.value" class="offline-cmd">runq serve -d</code>
        </div>
      </v-expand-transition>
      <v-container fluid class="pa-4 pa-md-6">
        <!-- No route transition ON PURPOSE: mode="out-in" delayed the new
             view until the old one's leave finished, and a poll-driven
             re-render inside that window could stall afterLeave — the old
             page (even the wrong component type) stayed on screen for
             seconds under the new URL (Codex finding, RQ-49). -->
        <router-view v-slot="{ Component, route: r }">
          <component :is="Component" :key="r.path" />
        </router-view>
      </v-container>
    </v-main>

    <!-- RQ-74: VSCode-style status bar — connection, targets, forwards,
         daemon identity. The one place that always answers "can I trust
         what this page shows right now". -->
    <StatusBar />
    <KeyboardLayer ref="keyboardLayer" />
  </v-app>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
import { useTheme, useDisplay } from 'vuetify'
import { useQueryClient } from '@tanstack/vue-query'
import { useConfigStore } from '@/stores/config'
import { useSettingsStore } from '@/stores/settings'
import { useProjectStore } from '@/stores/projects'
import { useConnection } from '@/composables/useConnection'
import { navRoomWanted } from '@/composables/useNavRoom'
import { useProjectColors } from '@/composables/useProjectColors'
import { useSidebarState } from '@/composables/useSidebarState'
import { middleEllipsis } from '@/utils/middleEllipsis'
import { useGpuQuery } from '@/queries/useGpuQuery'
import { qk } from '@/queries/keys'
import { useJobDetailQuery, useJobsListQuery } from '@/queries/useJobQueries'
import { useDraftsQuery } from '@/queries/useDraftQueries'
import { useViewsQuery } from '@/queries/useViewQueries'
import { activityMarker } from '@/utils/jobCells'
import { installFailureWatch } from '@/composables/useFailureWatch'
import type { TaskCountGroup } from '@/types/api'
import RunqLogo from '@/components/RunqLogo.vue'
import StatusBar from '@/components/StatusBar.vue'
import KeyboardLayer from '@/components/KeyboardLayer.vue'
import ProjectSidebarTree from '@/components/ProjectSidebarTree.vue'

const { t } = useI18n()
const route = useRoute()
const theme = useTheme()
const { mobile } = useDisplay()
const config = useConfigStore()
const settings = useSettingsStore()
const projects = useProjectStore()
const conn = useConnection()
const qc = useQueryClient()
// gpu chip in the app bar — caps-gated inside the query (enabled)
const { freeCount: gpuFree, totalCount: gpuTotal } = useGpuQuery()

const drawerOpen = ref(!mobile.value)
// The navigation is a rail when the user collapsed it, or while a page with
// a side panel asks for its room (useNavRoom). The toggle still works then:
// one click brings the full navigation (and the project tree) back until the
// page stops asking.
const { collapsed: userCollapsed, toggleCollapse: toggleUserCollapse } = useSidebarState()
const keepOpen = ref(false)
const collapsed = computed(() => userCollapsed.value || (navRoomWanted.value && !keepOpen.value))
watch(navRoomWanted, (wanted) => { if (!wanted) keepOpen.value = false })
const keyboardLayer = ref<InstanceType<typeof KeyboardLayer> | null>(null)
const jumpShortcut = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/i.test(navigator.platform) ? '⌘K' : 'Ctrl K'

const activeProject = computed(() => String(route.params.project ?? ''))
watch(activeProject, (p) => { if (p) projects.select(p) }, { immediate: true })

// Temporary drawers must not cover the dashboard on first load or after an
// iPad orientation change. Permanent desktop navigation remains open.
watch(mobile, (isMobile) => {
  drawerOpen.value = !isMobile
})

function toggleCollapse() {
  if (navRoomWanted.value && !userCollapsed.value) {
    keepOpen.value = !keepOpen.value
    return
  }
  toggleUserCollapse()
}

function toggleTheme() {
  const next = settings.theme === 'dark' ? 'light' : 'dark'
  settings.setTheme(next)
  theme.global.name.value = next
}

const navItems = computed(() => [
  {
    name: 'overview',
    label: t('nav.overview'),
    icon: 'mdi-view-dashboard-outline',
    to: { name: 'overview' },
  },
  {
    name: 'targets',
    label: t('nav.targets'),
    icon: 'mdi-server-network',
    to: { name: 'targets' },
  },
])

function isActive(name: string): boolean {
  return route.name === name
}

// Sidebar hints per project: is anything running / only queued (summed
// over its experiments' cell counts), and how many drafts wait for review.
const sidebarJobs = useJobsListQuery()
installFailureWatch(sidebarJobs.data)
const sidebarDrafts = useDraftsQuery()
const projectActivity = computed(() => {
  const sums = new Map<string, TaskCountGroup>()
  for (const j of sidebarJobs.data.value ?? []) {
    if (j.archived) continue
    const s = sums.get(j.project) ?? { total: 0, pending: 0, running: 0, completed: 0, failed: 0, unknown: 0 }
    s.total += j.tasks.total; s.pending += j.tasks.pending; s.running += j.tasks.running
    s.completed += j.tasks.completed; s.failed += j.tasks.failed; s.unknown = (s.unknown ?? 0) + (j.tasks.unknown ?? 0)
    sums.set(j.project, s)
  }
  const out = new Map<string, 'running' | 'queued'>()
  for (const [name, c] of sums) {
    const m = activityMarker(c)
    if (m) out.set(name, m)
  }
  return out
})
const projectDrafts = computed(() => {
  const out = new Map<string, number>()
  for (const d of sidebarDrafts.data.value ?? []) if (d.status === 'open') out.set(d.project, (out.get(d.project) ?? 0) + 1)
  return out
})

// Crumbs read names, not ids: the experiment's name and the version as
// cell@vN, or the view's title. Queries share keys with the active page.
const crumbJob = useJobDetailQuery(() => String(route.params.jobId ?? ''))
const crumbViews = useViewsQuery(() => activeProject.value)
const breadcrumbs = computed(() => {
  const detail = crumbJob.data.value
  const task = route.params.taskId ? detail?.tasks.find((x) => x.id === route.params.taskId) : undefined
  const items: { title: string; to?: object; disabled?: boolean }[] = []
  if (route.params.project) {
    const onProjectRoot = route.name === 'project' && route.query.tab !== 'views'
    items.push({
      title: String(route.params.project),
      to: onProjectRoot ? undefined : { name: 'project', params: { project: route.params.project } },
      disabled: onProjectRoot,
    })
  }
  if (route.name === 'project' && route.query.tab === 'views') {
    items.push({ title: t('project.tab_views'), disabled: true })
  }
  if (route.name === 'view' && route.params.name) {
    // project / section / view: the section links to its page; a view filed
    // under no section goes to the project's views
    const viewName = String(route.params.name)
    const found = (crumbViews.data.value ?? []).find((v) => v.name === viewName)
    items.push(found?.in_section
      ? { title: found.in_section, to: { name: 'project', params: { project: route.params.project }, query: { section: found.in_section } } }
      : { title: t('views.project_level_group'), to: { name: 'project', params: { project: route.params.project }, query: { tab: 'views' } } })
    items.push({
      title: middleEllipsis(found?.title || viewName, 52),
      disabled: true,
    })
  }
  if (route.params.jobId) {
    items.push({
      title: middleEllipsis(detail?.job.name || String(route.params.jobId).slice(0, 8), 48),
      to: route.params.taskId
        ? {
            name: 'job-detail',
            params: { project: route.params.project, jobId: route.params.jobId },
          }
        : undefined,
      disabled: !route.params.taskId,
    })
  }
  if (route.params.taskId) {
    items.push({
      title: task?.run_name ? `${task.run_name}@v${task.version ?? 1}` : String(route.params.taskId).slice(0, 8),
      disabled: true,
    })
  }
  if (route.params.draftId) {
    items.push({ title: t('drafts.crumb', { id: String(route.params.draftId).slice(0, 10) }), disabled: true })
  }
  return items
})

// One colour per project, shared with every job list.
const projectColor = useProjectColors()

function refreshShellData() {
  projects.fetch()
  // invalidating ['jobs'] refreshes every list variant wherever mounted
  qc.invalidateQueries({ queryKey: qk.jobs })
}

onMounted(async () => {
  try {
    if (!config.loaded) await config.fetchConfig()
    projects.fetch()
  } catch {}
})
</script>

<style scoped>
.project-row--open :deep(.v-list-item-title) {
  font-weight: 600;
  color: rgb(var(--v-theme-on-surface));
}
.proj-tail { display: inline-flex; align-items: center; gap: 6px; }
.proj-marker { width: 7px; height: 7px; border-radius: 50%; }
.proj-marker.running { background: rgb(var(--v-theme-info)); }
.proj-marker.queued { border: 1.5px solid rgb(var(--v-theme-neutral)); }
.proj-drafts {
  font-size: var(--fs-micro); line-height: 16px; min-width: 16px; padding: 0 4px; text-align: center;
  border-radius: 8px; border: var(--border-hairline) dashed rgb(var(--v-theme-on-surface-variant));
  color: rgb(var(--v-theme-on-surface-variant));
}
.jump-trigger {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  padding: 0 8px 0 9px;
  border-radius: var(--radius);
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
  background: rgb(var(--v-theme-surface));
  color: rgb(var(--v-theme-on-surface-variant));
  font-size: var(--fs-meta);
  cursor: pointer;
  transition: var(--transition);
}
.jump-trigger:hover {
  color: rgb(var(--v-theme-on-surface));
  border-color: rgb(var(--v-theme-on-surface), 0.35);
}
.jump-kbd {
  font-family: var(--font-mono);
  font-size: 11px;
  padding: 1px 5px;
  border-radius: var(--radius-sm);
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
  color: rgb(var(--v-theme-on-surface-variant));
}
@media (max-width: 600px) {
  .jump-trigger-text, .jump-kbd { display: none; }
}
/* Theme / collapse toggles are real buttons; match the nav list-item look. */
.nav-btn {
  text-transform: none;
  letter-spacing: 0;
}
/* Center the icon cleanly when the rail is collapsed (drop prepend gap). */
.nav-btn.justify-center :deep(.v-btn__prepend) {
  margin-inline: 0;
}
/* Nudge list-item prepend icons left to align with the nav visual grid. */
:deep(.v-list-item__prepend > .v-icon) {
  position: relative;
  left: -8px;
}
/* RQ-74: reconnect banner — amber, never red: the daemon being briefly away
   is a degraded state, not a failure verdict. */
.reconnect-banner {
  background: rgb(var(--v-theme-primary));
  color: rgb(var(--v-theme-on-primary));
}
.offline-cmd { font-family: var(--font-mono); font-size: var(--fs-meta); background: none; color: inherit; opacity: 0.85; }
</style>
