// @vitest-environment happy-dom
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createVuetify } from 'vuetify'
import * as vComponents from 'vuetify/components'
import * as vDirectives from 'vuetify/directives'
import { createPinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { createRouter, createMemoryHistory } from 'vue-router'
import { VueQueryPlugin, QueryClient } from '@tanstack/vue-query'
import en from '@/i18n/en.json'

const mockSections = [
  { name: 'unsorted', builtin: true, jobs: 1 },
  { id: 's1', name: 'F-round', builtin: false, jobs: 2 },
  { id: 's2', name: 'A1', builtin: false, jobs: 1 },
]

const mockJobs = [
  {
    id: 'ex111111',
    project: 'tij-slime',
    name: 'Peer full suite',
    description: 'Full suite run',
    status: 'running',
    section: 'F-round',
    target: 'tsubame',
    created_at: 1795580000,
    tasks: { total: 4, pending: 1, running: 2, completed: 1, failed: 0 },
  },
  {
    id: 'ex222222',
    project: 'tij-slime',
    name: 'A1 baseline',
    description: '',
    status: 'done',
    section: 'A1',
    target: 'tsubame',
    created_at: 1795570000,
    tasks: { total: 2, pending: 0, running: 0, completed: 2, failed: 0 },
  },
]

// 6 project-level views + 5 F-round views (reproduces the >3 chip truncation scenario)
const mockViews = [
  ...Array.from({ length: 5 }, (_, i) => ({
    project: 'tij-slime',
    name: `f-round-${i + 1}`,
    title: `F round study view number ${i + 1}`,
    updated_at: 1795500000 + i,
    in_section: 'F-round',
  })),
  ...Array.from({ length: 6 }, (_, i) => ({
    project: 'tij-slime',
    name: `seed-fix-${i + 1}`,
    title: `Seed fix comparison view ${i + 1}`,
    updated_at: 1795400000 + i,
  })),
]

vi.mock('@/apis/client', () => ({
  api: {
    get: vi.fn(async (path: string) => {
      if (path.endsWith('/sections')) return { sections: mockSections }
      if (path.endsWith('/views')) return mockViews
      if (path.includes('/jobs/ex')) {
        return {
          job: mockJobs[0],
          tasks: [],
          plan: { columns: [], rows: [], fixed: [], scheduler: [] },
        }
      }
      return {}
    }),
    post: vi.fn(async () => ({})),
    put: vi.fn(async () => ({})),
    del: vi.fn(async () => ({})),
    getList: vi.fn(async (path: string) => {
      if (path.includes('/projects')) return [{ name: 'tij-slime', work_dir: '/x', job_count: 2, archived: false }]
      if (path.includes('/jobs')) return mockJobs
      if (path.includes('/drafts')) return []
      return []
    }),
    getEnvelope: vi.fn(async () => ({ items: [], total: 0 })),
  },
}))

vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
vi.stubGlobal('visualViewport', undefined)

import ProjectJobs from './ProjectJobs.vue'
import ProjectSidebarTree from '@/components/ProjectSidebarTree.vue'

function createTestEnv() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', name: 'overview', component: { template: '<div/>' } },
      { path: '/projects/:project', name: 'project', component: ProjectJobs, props: true },
      { path: '/projects/:project/views/:name', name: 'view', component: { template: '<div class="view-stub"/>' }, props: true },
      { path: '/projects/:project/:jobId', name: 'job-detail', component: { template: '<div class="job-stub"/>' }, props: true },
    ],
  })
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const plugins = [
    createVuetify({ components: vComponents, directives: vDirectives }),
    createPinia(),
    createI18n({ legacy: false, locale: 'en', messages: { en } as any }),
    router,
    [VueQueryPlugin, { queryClient }] as any,
  ]
  return { router, plugins }
}

describe('Project UX overhaul', () => {
  beforeEach(() => {
    localStorage.clear()
    Object.defineProperty(window, 'innerWidth', { writable: true, configurable: true, value: 1440 })
    window.dispatchEvent(new Event('resize'))
  })

  it('keeps SectionCards and JobPreview closed by default and opens job detail on row click', async () => {
    const { router, plugins } = createTestEnv()
    await router.push('/projects/tij-slime')
    const wrapper = mount({ template: '<router-view />' }, { global: { plugins } })
    await flushPromises()

    // SectionCards collapsed by default; job list immediately visible
    expect(wrapper.find('.section-cards').exists()).toBe(false)
    expect(wrapper.find('.project-page.with-preview').exists()).toBe(false)
    expect(wrapper.text()).toContain('Peer full suite')

    // Toggle Section overview cards on demand
    await wrapper.find('.overview-toggle').trigger('click')
    expect(wrapper.find('.section-cards').exists()).toBe(true)

    // Clicking preview button opens right-side preview without leaving the page
    const previewBtn = wrapper.find('.preview-btn')
    expect(previewBtn.exists()).toBe(true)
    await previewBtn.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query.exp).toBe('ex111111')
    expect(wrapper.find('.project-page.with-preview').exists()).toBe(true)

    // Clicking the job row itself navigates directly to job-detail
    await wrapper.find('.job-row').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.name).toBe('job-detail')
    expect(router.currentRoute.value.params.jobId).toBe('ex111111')
  })

  it('lists all 11 views (including >3 project-level views) without truncation in the Views tab', async () => {
    const { router, plugins } = createTestEnv()
    await router.push('/projects/tij-slime?tab=views')
    const wrapper = mount({ template: '<router-view />' }, { global: { plugins } })
    await flushPromises()

    // Every single view — including the 4th, 5th, and 6th project-level views — is rendered and clickable
    const rows = wrapper.findAll('.catalog-row')
    expect(rows.length).toBe(11)
    expect(wrapper.text()).toContain('Seed fix comparison view 6')
    expect(wrapper.text()).toContain('F round study view number 5')

    // Instant keyword filter narrows views cleanly
    const search = wrapper.find('.views-catalog .search-input')
    await search.setValue('seed-fix-6')
    expect(wrapper.findAll('.catalog-row').length).toBe(1)
    expect(wrapper.text()).toContain('Seed fix comparison view 6')
  })

  it('shows a section page as its views on top and its experiments below', async () => {
    const { router, plugins } = createTestEnv()
    await router.push('/projects/tij-slime?section=F-round')
    const wrapper = mount({ template: '<router-view />' }, { global: { plugins } })
    await flushPromises()

    const block = wrapper.find('.section-views')
    expect(block.exists()).toBe(true)
    expect(block.findAll('.sv-row').length).toBe(5)
    expect(block.text()).toContain('F round study view number 1')
    // the experiments follow, and the old "Views N" shortcut is gone
    expect(wrapper.text()).toContain('Peer full suite')
    expect(wrapper.find('.section-views-chip').exists()).toBe(false)
    expect(wrapper.html().indexOf('section-views')).toBeLessThan(wrapper.html().indexOf('Peer full suite'))
  })

  it('shows no empty views block for a section without views', async () => {
    const { router, plugins } = createTestEnv()
    await router.push('/projects/tij-slime?section=A1')
    const wrapper = mount({ template: '<router-view />' }, { global: { plugins } })
    await flushPromises()
    expect(wrapper.find('.section-views').exists()).toBe(false)
    expect(wrapper.text()).toContain('A1 baseline')
  })

  it('keeps the picked section when switching between experiments and the views index', async () => {
    const { router, plugins } = createTestEnv()
    await router.push('/projects/tij-slime?section=F-round')
    const wrapper = mount({ template: '<router-view />' }, { global: { plugins } })
    await flushPromises()
    await wrapper.findAll('.mode-tab')[1].trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toMatchObject({ tab: 'views', section: 'F-round' })
    expect(wrapper.findAll('.catalog-row').length).toBe(5)
    // a group title opens that section's page
    const title = wrapper.find('.group-title.link')
    expect(title.attributes('href')).toContain('section=F-round')
    await wrapper.findAll('.mode-tab')[0].trigger('click')
    await new Promise((r) => setTimeout(r, 0))
    await flushPromises()
    expect(router.currentRoute.value.query.section).toBe('F-round')
    expect(router.currentRoute.value.query.tab).toBeUndefined()
  })

  it('draws the sidebar as one tree of sections, opening the one the view belongs to', async () => {
    const { router, plugins } = createTestEnv()
    await router.push('/projects/tij-slime/views/f-round-3')
    const wrapper = mount(ProjectSidebarTree, {
      props: { project: 'tij-slime', jobCount: 2 },
      global: { plugins },
    })
    await flushPromises()
    const labels = wrapper.findAll('.tree-label').map((l) => l.text())
    expect(labels).toEqual(['Unsorted', 'F-round', 'A1', 'Project-level views'])
    // F-round is open (its 5 views), the project-level group is not
    expect(wrapper.findAll('.tree-view-item').length).toBe(5)
    expect(wrapper.find('.tree-view-item.on').text()).toContain('F round study view number 3')
    expect(wrapper.text()).not.toContain('Experiments')
  })

  it('expands views in ProjectSidebarTree automatically when visiting a View route', async () => {
    const { router, plugins } = createTestEnv()
    await router.push('/projects/tij-slime/views/seed-fix-6')
    const wrapper = mount(ProjectSidebarTree, {
      props: { project: 'tij-slime', jobCount: 2 },
      global: { plugins },
    })
    await flushPromises()

    // Sidebar tree automatically expands the project's views and highlights seed-fix-6
    const activeItem = wrapper.find('.tree-view-item.on')
    expect(activeItem.exists()).toBe(true)
    expect(activeItem.text()).toContain('Seed fix comparison view 6')
  })
})
