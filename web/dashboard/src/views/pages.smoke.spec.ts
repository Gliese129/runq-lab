// @vitest-environment happy-dom
// Every page mounts against realistic answers, on every tab: a setup that
// reads a ref before it exists only shows when the page really runs.
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import i18n from '@/plugins/i18n'
import type { DraftResult, ExperimentView, FlowRunDetail, FlowRunSummary, RunView } from '@/types/api'

const run = (id: string, step: string, status: string, extra: Partial<RunView> = {}): RunView =>
  ({ id, step, status, params: { model: id }, target: 'tsubame', flow_run_id: 'fr-1', project: 'p', shard_count: 1, role: 'new', ...extra })
const runs = [
  run('tk-1', 'votes', 'success', { elapsed_seconds: 15120 }),
  run('tk-2', 'train', 'failed', { cell: 1, experiment_id: 'ex-1', external_id: '9762133', sched_name: 'rq-tk-2', status_source: 'inferred', provisional: true }),
  run('tk-3', 'train', 'running', { cell: 2, experiment_id: 'ex-1', started_at: 1 }),
]
const counts = (completed: number, failed: number, running: number) => ({ total: completed + failed + running, completed, failed, running, pending: 0 })
const steps = [
  { name: 'votes', kind: 'run' as const, runs: ['tk-1'], counts: counts(1, 0, 0) },
  { name: 'train', kind: 'run' as const, upstream: ['votes'], runs: ['tk-2', 'tk-3'], experiment_id: 'ex-1', table: '训练', cells: [1, 2], counts: counts(0, 1, 1) },
]
const summary: FlowRunSummary = {
  id: 'fr-1', project: 'p', flow: 'AR 10350', seq: 2, section: 'main', status: 'running', target: 'tsubame', archived: false,
  created_at: Date.now() / 1000 - 3600, runs: counts(1, 1, 1), new: 3, reused: 0, steps,
}
const detail: FlowRunDetail = {
  flow_run: summary, steps, runs, edges: [{ run: 'tk-2', upstream: 'tk-1', kind: 'read' }, { run: 'tk-2', upstream: 'tk-9', kind: 'read' }],
  upstreams: [run('tk-9', 'cache', 'success', { role: undefined, flow_run_id: 'fr-old' })],
}
const table: ExperimentView = {
  id: 'ex-1', project: 'p', flow: 'AR 10350', section: 'main', name: '训练', tags: ['train'], archived: false, baseline_cell: '#1', cell_count: 2,
  cells: [1, 2].map((n) => ({
    id: `ce-${n}`, ordinal: n, params: { model: n === 1 ? 'original' : 'paired', seed: 1 }, shown: [`tk-${n + 1}`],
    versions: [{ version: 1, flow_run_id: 'fr-1', runs: [`tk-${n + 1}`], status: 'running', template: 'python3 train.py {{model}}' }],
  })),
  flow_runs: [summary, { ...summary, id: 'fr-0', seq: 1, status: 'done' }],
}
const draft: DraftResult = {
  draft: { id: 'dr-1', rev: 1, project: 'p', flow: 'AR 10350', section: 'main', target: 'tsubame', source_path: 'flows/a.yaml', new: 1, reused: 1, created_at: 1, expires_at: Date.now() / 1000 + 3600 },
  plan: { flow: 'AR 10350', steps: [{ name: 'train', kind: 'run', into: '训练', baseline: 'train#1', upstream: ['votes'] }], runs: [
    { key: 'train#1', step: 'train', into: '训练', params: {}, cell_params: { model: 'original' }, command: 'train original', shards: 1, decision: 'reuse', reused: ['tk-2'] },
    { key: 'train#2', step: 'train', into: '训练', params: {}, cell_params: { model: 'paired' }, command: 'train paired', shards: 1, decision: 'new', note: '上一版失败' },
  ] },
  source: 'steps: {}', cells: { 'train#1': { ordinal: 1, version: 1, last_status: 'success' }, 'train#2': { ordinal: 2, version: 2, last_status: 'failed' } },
  preview: 'data: /x\n\n── submit command (run 1 of 1, step train) ──\nqsub -N rq run.sh\n\n── run.sh (run 1 of 1) ──\n#!/bin/sh', preflight: [{ name: 'disk', status: 'warning', detail: '/gs 3% free' }],
}

vi.mock('@/apis/flowRuns', () => ({
  flowRunsApi: {
    list: vi.fn(async () => [summary]), listByProject: vi.fn(async () => [summary]), listArchived: vi.fn(async () => ({ items: [] })),
    get: vi.fn(async () => detail), activity: vi.fn(async () => ({ tasks: [] })), rerun: vi.fn(async () => draft), kill: vi.fn(async () => ({})),
  },
  searchApi: { find: vi.fn(async () => ({ runs: [], flow_runs: [], tables: [] })), inProject: vi.fn(async () => ({ runs: [], flow_runs: [], tables: [] })) },
}))
vi.mock('@/apis/tables', () => ({ tablesApi: {
  list: vi.fn(async () => [table]), get: vi.fn(async () => table), select: vi.fn(async () => ({})), metricKeys: vi.fn(async () => []),
  defaultViews: vi.fn(async () => ({ job_id: 'ex-1', views: [], specs: [] })), curves: vi.fn(async () => ({ job_id: 'ex-1', pins: [], curves: [], unreadable: [] })),
  results: vi.fn(async () => ({ n: 0, schema: { groups: [], tasks: [], axes: {}, x_axes: [], metrics: [] }, cols: { ts: [], axes: {}, metrics: {} } })),
} }))
vi.mock('@/apis/runs', () => ({
  DEFAULT_LOG_MAX_BYTES: 1000,
  runsApi: {
    get: vi.fn(async (id: string) => ({ ...(runs.find((r) => r.id === id) ?? runs[0]), command: 'python3 train.py', task_dir: '/gs/tk' })),
    log: vi.fn(async () => ({ lines: ['hello'], offset: 0, next_offset: 6, size: 6, total_lines: 1 })), logStream: vi.fn(() => ({ addEventListener() {}, close() {} })),
    metrics: vi.fn(async () => []), inputs: vi.fn(async () => [{ kind: 'read', upstream: 'tk-1', task_dir: '/gs/tk-1', source: 'ref' }]),
  },
}))
vi.mock('@/apis/drafts', () => ({ draftsApi: { get: vi.fn(async () => draft), regroup: vi.fn(async () => draft), submit: vi.fn(), discard: vi.fn() } }))
vi.mock('@/apis/sections', () => ({ sectionsApi: { list: vi.fn(async () => [{ name: 'unsorted', builtin: true, flows: 0 }, { name: 'main', builtin: false, flows: 1 }]) } }))
vi.mock('@/apis/views', () => ({ viewsApi: { list: vi.fn(async () => [{ project: 'p', name: 'v', title: 'Accuracy', updated_at: 1, source_path: '', in_section: 'main' }]), get: vi.fn(async () => null), render: vi.fn(async () => ({ rows: [], columns: [], sources: [], extra: [], row_keys: [] })) } }))
vi.mock('@/apis/projects', () => ({ projectsApi: { list: vi.fn(async () => [{ name: 'p', job_count: 1 }]), archived: vi.fn(async () => ({ items: [], total: 0 })), summary: vi.fn(async () => []) } }))
vi.mock('@/apis/files', () => ({ filesApi: { list: vi.fn(async () => []) } }))

async function open(path: string) {
  const router = createRouter({ history: createMemoryHistory(), routes: (await import('@/plugins/router')).default.options.routes[0].children!.map((r) => ({ ...r, path: '/' + r.path })) })
  await router.push(path)
  const errors: unknown[] = []
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const wrapper = mount({ template: '<v-app><router-view /></v-app>' }, {
    global: {
      plugins: [router, i18n, createPinia(), createVuetify({ components }), [VueQueryPlugin, { queryClient }]],
      config: { errorHandler: (e: unknown) => { errors.push(e) } },
    },
  })
  for (let i = 0; i < 6; i++) { await flushPromises(); await new Promise((r) => setTimeout(r, 5)) }
  return { wrapper, router, errors, queryClient }
}

describe('pages', () => {
  afterEach(() => { document.body.innerHTML = '' })

  it.each([
    ['/', 'AR 10350'],
    ['/projects/p', 'AR 10350'],
    ['/projects/p?section=main', '训练'],
    ['/projects/p?tab=views', 'Accuracy'],
    ['/projects/p/fr-1', '训练'],
    ['/projects/p/fr-1/tk-1', '4h 12m'],
    ['/projects/p/fr-1?tab=curves', 'train'],
    ['/projects/p/fr-1?tab=files', '/gs/tk'],
    ['/projects/p/fr-1?tab=params', 'python3 train.py'],
    ['/projects/p/ex-1', 'original'],
    ['/projects/p/ex-1?tab=results', '训练'],
    ['/projects/p/ex-1?tab=curves', '训练'],
    ['/projects/p/ex-1?tab=files', '/gs/tk'],
    ['/drafts/dr-1', 'train paired'],
    ['/nowhere', ''],
  ])('%s mounts', async (path, text) => {
    const { wrapper, errors } = await open(path)
    expect(errors).toEqual([])
    expect(wrapper.text()).toContain(text)
    wrapper.unmount()
  })

  it('a graph opens on the failed run, has a rerun for it and no cancel', async () => {
    const { wrapper } = await open('/projects/p/fr-1')
    expect(wrapper.find('.graph').exists()).toBe(true)
    expect(wrapper.find('.step-runs .place.on').attributes('aria-label')).toContain('#1')
    const panel = wrapper.find('.run-panel')
    expect(panel.text()).toContain(i18n.global.t('run.inferred'))
    expect(panel.text()).toContain(i18n.global.t('run.provisional'))
    expect(panel.findAll('button').map((b) => b.text())).toContain(i18n.global.t('run.rerun'))
    expect(panel.text()).not.toContain(i18n.global.t('graph.kill_all'))
    wrapper.unmount()
  })

  it('steps that wait for nothing stand side by side, without a graph', async () => {
    const { flowRunsApi } = await import('@/apis/flowRuns')
    vi.mocked(flowRunsApi.get).mockResolvedValueOnce({ ...detail, edges: [], upstreams: [], steps: steps.map((s) => ({ ...s, upstream: undefined })) })
    const { wrapper } = await open('/projects/p/fr-1/tk-3')
    expect(wrapper.find('.graph').exists()).toBe(false)
    expect(wrapper.findAll('.step-card')).toHaveLength(2)
    expect(wrapper.findAll('.place.on')).toHaveLength(1)
    expect(wrapper.find('.run-panel .title').text()).toContain('train')
    wrapper.unmount()
  })

  it('runs what succeeded again only from the menu', async () => {
    const { flowRunsApi } = await import('@/apis/flowRuns')
    const { wrapper } = await open('/projects/p/fr-1')
    const texts = () => wrapper.findAll('button').map((b) => b.text())
    expect(texts()).toContain(i18n.global.t('graph.rerun_failed'))
    expect(texts()).not.toContain(i18n.global.t('graph.rerun_all'))
    await wrapper.findAll('button').find((b) => b.text() === i18n.global.t('graph.rerun_failed'))!.trigger('click')
    expect(vi.mocked(flowRunsApi.rerun)).toHaveBeenLastCalledWith('fr-1', {})
    wrapper.unmount()
    const done = await open('/projects/p/fr-1/tk-1') // succeeded: no rerun of its own
    expect(done.wrapper.find('.run-panel').findAll('button').map((b) => b.text())).not.toContain(i18n.global.t('run.rerun'))
    done.wrapper.unmount()
  })

  it('cancelling asks what to do with runs another flow run needs', async () => {
    const { flowRunsApi } = await import('@/apis/flowRuns')
    const shared = (status: string) => run('tk-3', 'train', status, { cell: 2, shared_with: [{ id: 'fr-7', flow: 'AR 99', seq: 4 }] })
    const button = (text: string) => [...document.querySelectorAll('button')].find((b) => b.textContent?.trim() === text)!
    const cancel = async (more: RunView[]) => {
      vi.mocked(flowRunsApi.get).mockResolvedValue({ ...detail, runs: [runs[0]!, runs[1]!, shared('running'), ...more] })
      const { wrapper } = await open('/projects/p/fr-1')
      await wrapper.findAll('button').find((b) => b.text() === i18n.global.t('graph.kill_all'))!.trigger('click')
      await flushPromises()
      return wrapper
    }
    let wrapper = await cancel([run('tk-4', 'train', 'pending', { cell: 3 })])
    expect(document.body.textContent).toContain('AR 99 #4')
    button(i18n.global.t('confirm.kill_graph_do', { n: 1 })).click()
    await flushPromises()
    expect(flowRunsApi.kill).toHaveBeenLastCalledWith('fr-1', false)
    wrapper.unmount()
    document.body.innerHTML = ''

    // Only shared runs left: there is one thing to pick.
    wrapper = await cancel([])
    expect(document.querySelectorAll('input[type=radio]').length).toBe(1)
    button(i18n.global.t('confirm.kill_graph_do', { n: 1 })).click()
    await flushPromises()
    expect(flowRunsApi.kill).toHaveBeenLastCalledWith('fr-1', true)
    wrapper.unmount()
    vi.mocked(flowRunsApi.get).mockResolvedValue(detail)
  })

  it('a table says nothing about how its runs went', async () => {
    const { wrapper } = await open('/projects/p/ex-1')
    const text = wrapper.text()
    for (const s of ['running', 'failed', 'success', 'pending']) expect(text).not.toContain(i18n.global.t(`status.task.${s}`))
    wrapper.unmount()
  })

  it('a link naming a flow run makes it the table’s source', async () => {
    const { tablesApi } = await import('@/apis/tables')
    const { wrapper, router } = await open('/projects/p/ex-1?run=fr-0')
    expect(tablesApi.select).toHaveBeenCalledWith('ex-1', 'fr-0')
    expect(router.currentRoute.value.query.run).toBeUndefined()
    wrapper.unmount()
  })

  it.each(['conflict', 'reconnect'])('requires review of a changed draft after %s', async (mode) => {
    const { draftsApi } = await import('@/apis/drafts')
    const { ApiError } = await import('@/apis/client')
    const { useConfirm } = await import('@/composables/useConfirm')
    const { qk } = await import('@/queries/keys')
    const { wrapper, queryClient } = await open('/drafts/dr-1')
    const revised = { ...draft, draft: { ...draft.draft, rev: 2, new: 2, reused: 0 } }
    const submit = vi.mocked(draftsApi.submit).mockReset()
    await wrapper.get('.ghost-btn.main').trigger('click')
    expect(useConfirm().visible.value).toBe(true)
    if (mode === 'conflict') {
      submit.mockRejectedValueOnce(new ApiError('review', 409, '/drafts/dr-1/submit', 'changed'))
      vi.mocked(draftsApi.get).mockResolvedValueOnce(revised)
    } else {
      queryClient.setQueryData(qk.draft('dr-1'), revised)
    }
    useConfirm().settle(true)
    await flushPromises()
    expect(submit).toHaveBeenCalledTimes(mode === 'conflict' ? 1 : 0)
    expect(wrapper.get('[role=alert]').text()).toContain('1 → 2')
    expect(wrapper.get('[role=alert]').text()).not.toContain('tsubame → tsubame')
    await wrapper.get('.ghost-btn.main').trigger('click')
    submit.mockResolvedValueOnce({ flow_run_id: 'fr-1', new_runs: 2, reused: 0, draft_id: 'dr-1' })
    useConfirm().settle(true)
    await flushPromises()
    expect(submit).toHaveBeenLastCalledWith('dr-1', 2)
    wrapper.unmount()
  })

  it('an expired draft says how to make it again', async () => {
    const { draftsApi } = await import('@/apis/drafts')
    const { ApiError } = await import('@/apis/client')
    vi.mocked(draftsApi.get).mockRejectedValueOnce(new ApiError('gone', 404, '/drafts/dr-1', 'expired'))
    const { wrapper } = await open('/drafts/dr-1')
    expect(wrapper.text()).toContain(i18n.global.t('drafts.expired'))
    expect(wrapper.text()).toContain('runq draft')
    wrapper.unmount()
  })
})
