<template>
  <aside class="preview" :aria-label="t('preview.title')">
    <template v-if="detail">
      <div class="d-flex align-center ga-2">
        <StatusDot :status="detail.job.status" kind="job" :size="8" />
        <div class="title text-truncate" :title="detail.job.name || detail.job.id">{{ detail.job.name || detail.job.id }}</div>
        <v-spacer />
        <v-btn size="small" variant="text" :to="{ name: 'job-detail', params: { project: detail.job.project, jobId: detail.job.id } }">
          {{ t('preview.open') }}<v-icon end size="14">mdi-arrow-right</v-icon>
        </v-btn>
        <button
          type="button"
          class="close-btn"
          :title="t('preview.close')"
          :aria-label="t('preview.close')"
          @click="emit('close')"
        >
          <v-icon size="16">mdi-close</v-icon>
        </button>
      </div>
      <div class="meta">
        <code>{{ detail.job.id.slice(0, 8) }}</code>
        <span>{{ detail.job.project }}</span>
        <span v-if="detail.job.section">· {{ detail.job.section }}</span>
        <span>· {{ detail.job.target }}</span>
      </div>
      <div v-if="detail.job.description" class="desc">{{ detail.job.description }}</div>
      <div class="d-flex align-center ga-2 my-3">
        <SegmentedProgress :counts="detail.job.tasks" :height="4" style="width: 120px" />
        <span class="text-caption text-on-surface-variant">{{ detail.job.tasks.completed }}/{{ detail.job.tasks.total }}</span>
      </div>
      <!-- the same rows as the experiment's Cells tab, without selection:
           name, state, version, what the cell changes -->
      <CellsTable
        v-if="detail.plan"
        :plan="detail.plan" :cells="cells" :status-of="(v) => v.status" :metrics="[]" compact
        @open="(i) => openTask(i)"
      />
    </template>
    <v-skeleton-loader v-else-if="query.isLoading.value" type="article" />
  </aside>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { useJobDetailQuery } from '@/queries/useJobQueries'
import { inPlanOrder, jobCells } from '@/utils/jobCells'
import CellsTable from './CellsTable.vue'
import StatusDot from './StatusDot.vue'
import SegmentedProgress from './SegmentedProgress.vue'

const props = defineProps<{ jobId: string }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const router = useRouter()
const query = useJobDetailQuery(() => props.jobId)
const detail = computed(() => query.data.value ?? null)
const cells = computed(() => inPlanOrder(jobCells(detail.value?.tasks ?? [], detail.value?.pinned), detail.value?.plan))

function openTask(i: number) {
  const d = detail.value
  if (!d) return
  // the cell opens on its experiment's page, details unfolded, as it would there
  router.push({ name: 'job-detail', params: { project: d.job.project, jobId: d.job.id }, query: { cell: cells.value[i].name } })
}
</script>

<style scoped>
.preview {
  position: sticky;
  top: 64px;
  max-height: calc(100vh - 96px);
  overflow: auto;
  padding: 14px 16px;
  border-radius: var(--radius-lg);
  background: rgb(var(--v-theme-surface));
  border: var(--border-hairline) solid rgb(var(--v-theme-outline-variant));
}
.title { font-size: var(--fs-heading); font-weight: 500; }
.meta { display: flex; flex-wrap: wrap; gap: 6px; font-size: var(--fs-meta); color: rgb(var(--v-theme-on-surface-variant)); margin-top: 2px; }
.meta code { font-family: var(--font-mono); background: none; padding: 0; }
.desc { font-size: var(--fs-base); margin-top: 8px; color: rgb(var(--v-theme-on-surface)); }
.close-btn {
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
}
.close-btn:hover {
  background: rgb(var(--v-theme-on-surface), 0.08);
  color: rgb(var(--v-theme-on-surface));
}
</style>
