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
                    :title="projectActivity.get(proj.name) === 'running' ? t('status.task.running') : t('status.task.pending')"
                  />
                </span>
              </template>
            </v-list-item>

            <ProjectSidebarTree
              v-if="activeProject === proj.name"
              :project="proj.name"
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
          <component :is="Component" :key="pageKey(r)" />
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
import { useRoute, type RouteLocationNormalizedLoaded } from 'vue-router'
import { useTheme, useDisplay } from 'vuetify'
import { useQueryClient } from '@tanstack/vue-query'
import { useConfigStore } from '@/stores/config'
import { useSettingsStore } from '@/stores/settings'
import { useProjectStore } from '@/stores/projects'
import { useConnection } from '@/composables/useConnection'
import { useProjectColors } from '@/composables/useProjectColors'
import { useSidebarState } from '@/composables/useSidebarState'
import { middleEllipsis } from '@/utils/middleEllipsis'
import { useGpuQuery } from '@/queries/useGpuQuery'
import { qk } from '@/queries/keys'
import { useDraftQuery } from '@/queries/useDraftQueries'
import { useFlowRunQuery, useFlowRunsQuery } from '@/queries/useFlowRunQueries'
import { useTableQuery } from '@/queries/useTableQueries'
import { useViewsQuery } from '@/queries/useViewQueries'
import { installFailureWatch } from '@/composables/useFailureWatch'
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
const { collapsed, toggleCollapse } = useSidebarState()
const keyboardLayer = ref<InstanceType<typeof KeyboardLayer> | null>(null)
const jumpShortcut = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/i.test(navigator.platform) ? '⌘K' : 'Ctrl K'

const activeProject = computed(() => String(route.params.project ?? ''))
watch(activeProject, (p) => { if (p) projects.select(p) }, { immediate: true })

// Temporary drawers must not cover the dashboard on first load or after an
// iPad orientation change. Permanent desktop navigation remains open.
watch(mobile, (isMobile) => {
  drawerOpen.value = !isMobile
})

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

// Picking another run of a graph changes the URL, not the page.
function pageKey(r: RouteLocationNormalizedLoaded): string {
  return r.name === 'flow-run' ? `flow-run/${String(r.params.flowRunId)}` : r.path
}

// Sidebar hints per project: is anything running, or only queued.
const flowRuns = useFlowRunsQuery()
installFailureWatch(flowRuns.data)
const projectActivity = computed(() => {
  const out = new Map<string, 'running' | 'queued'>()
  for (const f of flowRuns.data.value ?? []) {
    if (f.status === 'running') out.set(f.project, 'running')
    else if (f.status === 'pending' && !out.has(f.project)) out.set(f.project, 'queued')
  }
  return out
})

// Crumbs read names, not ids: project › section › flow or table or view.
// Queries share keys with the open page.
const crumbRun = useFlowRunQuery(() => String(route.params.flowRunId ?? ''))
const crumbTable = useTableQuery(() => String(route.params.tableId ?? ''))
const crumbDraft = useDraftQuery(() => String(route.params.draftId ?? ''))
const crumbViews = useViewsQuery(() => activeProject.value)
const breadcrumbs = computed(() => {
  const items: { title: string; to?: object; disabled?: boolean }[] = []
  const project = String(route.params.project ?? '')
  const push = (title: string, to?: object) => items.push({ title, to, disabled: !to })
  const inSection = (section?: string) => {
    if (section && section !== 'unsorted') push(section, { name: 'project', params: { project }, query: { section } })
  }
  if (project) push(project, route.name === 'project' && !route.query.section ? undefined : { name: 'project', params: { project } })
  if (route.name === 'project' && typeof route.query.section === 'string') {
    push(route.query.section === 'unsorted' ? t('sections.unsorted') : route.query.section)
  }
  if (route.name === 'flow-run') {
    const fr = crumbRun.data.value?.flow_run
    inSection(fr?.section)
    push(fr ? `${middleEllipsis(fr.flow, 48)} #${fr.seq}` : String(route.params.flowRunId))
  }
  if (route.name === 'table') {
    const tb = crumbTable.data.value
    inSection(tb?.section)
    push(middleEllipsis(tb?.name ?? String(route.params.tableId), 52))
  }
  if (route.name === 'view') {
    const name = String(route.params.name ?? '')
    const found = (crumbViews.data.value ?? []).find((v) => v.name === name)
    inSection(found?.in_section)
    push(middleEllipsis(found?.title || name, 52))
  }
  if (route.name === 'draft') {
    const d = crumbDraft.data.value?.draft
    if (d) {
      push(d.project, { name: 'project', params: { project: d.project } })
      if (d.section !== 'unsorted') push(d.section, { name: 'project', params: { project: d.project }, query: { section: d.section } })
      push(middleEllipsis(d.flow, 48))
    }
    push(String(route.params.draftId))
  }
  return items
})

// One colour per project, shared with every job list.
const projectColor = useProjectColors()

function refreshShellData() {
  projects.fetch()
  // every list variant, wherever mounted
  qc.invalidateQueries({ queryKey: qk.flowRuns })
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
/* The nav's icons and words sit on the footer buttons' grid. */
:deep(.v-list-item__prepend > .v-list-item__spacer) { width: 12px; }
/* RQ-74: reconnect banner — amber, never red: the daemon being briefly away
   is a degraded state, not a failure verdict. */
.reconnect-banner {
  background: rgb(var(--v-theme-primary));
  color: rgb(var(--v-theme-on-primary));
}
.offline-cmd { font-family: var(--font-mono); font-size: var(--fs-meta); background: none; color: inherit; opacity: 0.85; }
</style>
