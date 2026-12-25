// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { nextTick } from 'vue'
import axios from 'axios'
import { api } from '@/apis/client'
import { configApi } from '@/apis/config'
import { flowRunsApi } from '@/apis/flowRuns'
import { connected, onApiError, onApiSuccess } from '@/composables/useConnection'
import i18n from '@/plugins/i18n'
import { qk } from '@/queries/keys'
import StatusBar from './StatusBar.vue'

afterEach(() => {
  vi.restoreAllMocks()
  onApiSuccess()
})

it('does not count superseded requests as connection failures', async () => {
  for (let i = 0; i < 2; i++) {
    const err = await api.get('/health', { signal: AbortSignal.abort() }).catch(e => e)
    expect(axios.isCancel(err)).toBe(true)
  }
  expect(connected.value).toBe(true)
})

it('refreshes idle queries on recovery without restarting an in-flight cached query', async () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  qc.setQueryData(qk.flowRuns, [])
  const list = vi.spyOn(flowRunsApi, 'list').mockImplementation(() => new Promise(() => {}))
  const health = vi.spyOn(configApi, 'health').mockRejectedValue(new Error('offline'))
  const wrapper = mount(StatusBar, {
    global: {
      plugins: [i18n, [VueQueryPlugin, { queryClient: qc }]],
      stubs: { VFooter: { template: '<div><slot /></div>' }, VSpacer: true, RouterLink: true },
    },
  })
  try {
    await flushPromises()
    onApiError('Network Error')
    onApiError('Network Error')
    await nextTick()
    expect(connected.value).toBe(false)
    onApiSuccess()
    await flushPromises()
    expect(health).toHaveBeenCalledTimes(2)
    expect(list).toHaveBeenCalledTimes(1)
    expect(list.mock.calls[0]![0]?.signal?.aborted).toBe(false)
  } finally {
    wrapper.unmount()
    qc.clear()
  }
})
