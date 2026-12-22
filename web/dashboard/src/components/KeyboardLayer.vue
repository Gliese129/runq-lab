<template>
  <!-- ⌘K / Ctrl+K: where is it? A run by its tk- id, its scheduler job
       number or the name qstat prints; a flow, a table or a view by name,
       tag or id; a table by a param of its cells (kl=0.05). Archived ones
       are found too, and say so. -->
  <v-dialog v-model="jumpOpen" max-width="680" scrim="rgba(0,0,0,0.25)" @after-leave="query = ''">
    <v-card class="jump">
      <input
        ref="input" v-model="query" class="jump-input" :placeholder="t('keys.jump_placeholder')"
        :aria-label="t('keys.jump')" @keydown.down.prevent="move(1)" @keydown.up.prevent="move(-1)"
        @keydown.enter.prevent="go(results[active])"
      >
      <div ref="listEl" class="jump-list" role="listbox">
        <div
          v-for="(r, i) in results" :key="r.key" class="jump-row" :class="{ on: i === active }"
          role="option" :aria-selected="i === active" @mousemove="active = i" @click="go(r)"
        >
          <span class="kind">{{ t('keys.kind_' + r.kind) }}</span>
          <StatusGlyph v-if="r.status" :status="r.status" still />
          <span class="label" :title="r.label">{{ r.label }}</span>
          <span v-if="r.mark" class="mark">{{ r.mark }}</span>
          <span class="sub" :title="r.sub">{{ r.archived ? `${t('job.archived_tag')} · ${r.sub}` : r.sub }}</span>
        </div>
        <div v-if="!results.length && !searching" class="jump-empty">{{ t('keys.nothing') }}</div>
      </div>
    </v-card>
  </v-dialog>

  <!-- ?: the shortcuts, all six -->
  <v-dialog v-model="helpOpen" max-width="360">
    <v-card class="pa-4">
      <div v-for="k in KEYS" :key="k.key" class="key-row"><kbd>{{ k.key }}</kbd><span>{{ t(k.label) }}</span></div>
    </v-card>
  </v-dialog>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute, useRouter } from 'vue-router'
import { keepPreviousData, useQuery } from '@tanstack/vue-query'
import { searchApi } from '@/apis/flowRuns'
import { viewsApi } from '@/apis/views'
import { qk } from '@/queries/keys'
import { useFlowRunsQuery } from '@/queries/useFlowRunQueries'
import { useProjectStore } from '@/stores/projects'
import { jumpHits, type Hit } from '@/utils/jump'
import type { ViewSummary } from '@/types/views'
import StatusGlyph from './StatusGlyph.vue'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const projects = useProjectStore()
const flowRuns = useFlowRunsQuery()

const KEYS = [
  { key: '⌘ K', label: 'keys.jump' },
  { key: '/', label: 'keys.search' },
  { key: 'Esc', label: 'keys.close' },
  { key: '↑ ↓', label: 'keys.move' },
  { key: '↵', label: 'keys.open' },
  { key: '?', label: 'keys.help' },
]

const jumpOpen = ref(false)
const helpOpen = ref(false)
const query = ref('')
const active = ref(0)
const input = ref<HTMLInputElement | null>(null)
const listEl = ref<HTMLElement | null>(null)
const views = ref<ViewSummary[]>([])

function openJump() { jumpOpen.value = true }
defineExpose({ openJump })

// Views load when the palette opens (one request per project, a handful).
watch(jumpOpen, async (open) => {
  if (!open) return
  await nextTick()
  input.value?.focus()
  views.value = (await Promise.all(projects.visible.map((p) => viewsApi.list(p.name).catch(() => [])))).flat()
})

// The rest is the server's to find: it knows every run that ever was.
const asked = ref('')
let timer = 0
watch(query, (q) => {
  window.clearTimeout(timer)
  timer = window.setTimeout(() => { asked.value = q.trim() }, 120)
})
const search = useQuery({
  queryKey: computed(() => qk.search(asked.value)),
  queryFn: ({ signal }) => searchApi.find(asked.value, { signal }),
  enabled: computed(() => jumpOpen.value && !!asked.value),
  placeholderData: keepPreviousData,
  staleTime: 10_000,
})
const searching = computed(() => query.value.trim() !== asked.value || search.isFetching.value)

const results = computed<Hit[]>(() => jumpHits({
  query: query.value, project: String(route.params.project ?? ''),
  found: query.value.trim() ? search.data.value ?? null : null,
  recent: flowRuns.data.value ?? [], views: views.value,
}))
watch(() => results.value.map((r) => r.key).join('\n'), () => { active.value = 0 })

function move(d: number) {
  const n = results.value.length
  if (!n) return
  active.value = (active.value + d + n) % n
  void nextTick(() => listEl.value?.querySelector('.on')?.scrollIntoView({ block: 'nearest' }))
}
function go(hit?: Hit) {
  if (!hit) return
  jumpOpen.value = false
  void router.push(hit.to)
}

function typing(e: KeyboardEvent): boolean {
  const el = e.target as HTMLElement | null
  return !!el && (el.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(el.tagName))
}
function onKey(e: KeyboardEvent) {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault()
    jumpOpen.value = !jumpOpen.value
    return
  }
  if (e.key === '?' && !typing(e) && !e.metaKey && !e.ctrlKey && !e.altKey) {
    e.preventDefault()
    helpOpen.value = !helpOpen.value
  }
}
onMounted(() => window.addEventListener('keydown', onKey))
onBeforeUnmount(() => { window.removeEventListener('keydown', onKey); window.clearTimeout(timer) })
</script>

<style scoped>
.jump { padding: 0; overflow: hidden; }
.jump-input {
  width: 100%; padding: 14px 16px; font-size: var(--fs-heading); outline: none; border: none;
  border-bottom: 1px solid rgb(var(--v-theme-outline-variant)); color: rgb(var(--v-theme-on-surface)); background: transparent;
}
.jump-list { max-height: 420px; overflow-y: auto; padding: 6px; }
.jump-row {
  display: flex; align-items: center; gap: 10px; min-height: var(--row-h); padding: 0 10px;
  border-radius: var(--radius-sm); cursor: pointer; font-size: var(--fs-meta);
}
.jump-row.on { background: rgb(var(--v-theme-on-surface), 0.07); }
.kind { flex: none; width: 44px; font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.label { flex: 0 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.mark { flex: none; font-family: var(--font-mono); font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant)); }
.sub {
  flex: 1 1 0; min-width: 90px; text-align: right; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
  font-size: var(--fs-micro); color: rgb(var(--v-theme-on-surface-variant));
}
.jump-empty { padding: 12px; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); }
.key-row { display: flex; align-items: center; gap: 12px; height: 30px; font-size: var(--fs-base); }
kbd {
  min-width: 44px; text-align: center; font-family: var(--font-mono); font-size: var(--fs-meta); padding: 2px 6px;
  border-radius: var(--radius-sm); border: 1px solid rgb(var(--v-theme-outline-variant));
}
</style>
