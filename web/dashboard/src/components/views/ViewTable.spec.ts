// @vitest-environment happy-dom
import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import { createVuetify } from 'vuetify'
import * as vComponents from 'vuetify/components'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/en.json'
import type { ViewResult } from '@/types/views'
import ViewTable from './ViewTable.vue'

const row = (series: string, score: number) => ({
  key: { series }, cells: [{ value: score, text: `${score}%` }], updated_at: 1, empty: false,
})
const result: ViewResult = {
  name: 'v', title: 'v', generated_at: 1, sources: [], extra: [], row_keys: ['series'],
  columns: [{ name: 'Score', better: 'higher' }],
  rows: [row('原模型 JA-plain | 准确率', 52), row('A1 JA-plain | 日文交付率', 90), row('A1 EN-plain | 准确率', 47)],
}

function render() {
  return mount(ViewTable, {
    props: { result },
    global: { plugins: [createVuetify({ components: vComponents }), createI18n({ legacy: false, locale: 'en', messages: { en } })] },
  })
}

describe('ViewTable', () => {
  it('puts the parts of a "a | b" key in their own sub-columns', () => {
    const w = render()
    expect(w.find('th.vt-key').attributes('colspan')).toBe('2')
    const first = w.findAll('tbody tr')[0].findAll('td.vt-part')
    expect(first.map((td) => td.text())).toEqual(['原模型 JA-plain', '|准确率'])
    expect(first[1].find('.vt-bar').exists()).toBe(true)
  })

  it('cuts a long text key in the middle and keeps the whole value on hover', () => {
    const path = '/home/2/user/fast/think-in-japanese-ab-merge-20261111/slime_grpo/configs/assets-ab-merge-g1.local.yaml'
    const w = mount(ViewTable, {
      props: { result: { ...result, row_keys: ['assets'], rows: [{ ...row('x', 1), key: { assets: path } }, { ...row('y', 2), key: { assets: 'short.yaml' } }] } },
      global: { plugins: [createVuetify({ components: vComponents }), createI18n({ legacy: false, locale: 'en', messages: { en } })] },
    })
    const keys = w.findAll('tbody td.vt-key span')
    expect(keys[0].text().length).toBe(32)
    expect(keys[0].text()).toContain('…')
    expect(keys[0].text().endsWith('g1.local.yaml')).toBe(true)
    expect(keys[0].attributes('title')).toBe(path)
    expect(keys[1].text()).toBe('short.yaml')
    expect(keys[1].attributes('title')).toBeUndefined()
  })

  it('sorts by a value column: high to low, low to high, then the view order', async () => {
    const w = render()
    const scores = () => w.findAll('tbody td.vt-num').map((td) => td.text())
    const header = w.find('.vt-sort')
    await header.trigger('click')
    expect(scores()).toEqual(['90%', '52%', '47%'])
    await header.trigger('click')
    expect(scores()).toEqual(['47%', '52%', '90%'])
    await header.trigger('click')
    expect(scores()).toEqual(['52%', '90%', '47%'])
  })

  it('regroups by the dragged key, remembers it, and goes back', async () => {
    const mk = (cond: string, model: string, v: number) => ({ key: { cond, model }, cells: [{ value: v, text: String(v) }], updated_at: 1, empty: false })
    const grouped: ViewResult = { ...result, row_keys: ['cond', 'model'], rows: [mk('en', 'A1', 1), mk('en', 'B', 2), mk('ja', 'A1', 3), mk('ja', 'B', 4)] }
    const open = () => mount(ViewTable, {
      props: { result: grouped, layoutId: 'p/v' },
      global: { plugins: [createVuetify({ components: vComponents }), createI18n({ legacy: false, locale: 'en', messages: { en } })] },
    })
    const rows = (w: ReturnType<typeof open>) => w.findAll('tbody tr').map((r) => r.findAll('td').map((c) => c.text()).join(','))
    const w = open()
    expect(rows(w)).toEqual(['en,A1,1', ',B,2', 'ja,A1,3', ',B,4'])
    const leads = () => w.findAll('tbody tr').map((r) => r.classes('vt-lead'))
    expect(leads()).toEqual([false, false, true, false])
    await w.find('.vt-sort').trigger('click') // sorted: no groups left to set apart
    expect(leads()).toEqual([false, false, false, false])
    await w.find('.vt-sort').trigger('click')
    await w.find('.vt-sort').trigger('click')
    // drag "model" to the left half of "cond" (boxes are laid out by hand here)
    const keys = w.findAll('.group-bar .key')
    keys.forEach((k, i) => { k.element.getBoundingClientRect = () => new DOMRect(100 * i, 0, 90, 26) })
    await keys[1].trigger('pointerdown', { button: 0, clientX: 140, clientY: 10 })
    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 20, clientY: 10 }))
    window.dispatchEvent(new PointerEvent('pointerup', { clientX: 20, clientY: 10 }))
    await w.vm.$nextTick()
    expect(rows(w)).toEqual(['A1,en,1', ',ja,3', 'B,en,2', ',ja,4'])
    expect(rows(open())).toEqual(rows(w))
    // and with the keyboard
    await w.findAll('.group-bar .key')[0].trigger('keydown', { key: 'ArrowRight' })
    expect(rows(w)[0]).toBe('en,A1,1')
    await w.findAll('.group-bar .key')[0].trigger('keydown', { key: 'ArrowRight' })
    await w.find('.vt-reset').trigger('click')
    expect(rows(w)).toEqual(['en,A1,1', ',B,2', 'ja,A1,3', ',B,4'])
  })

  it('sizes a column by its edge and keeps the others as they were', async () => {
    const w = render()
    const grips = w.findAll('.col-grip')
    expect(grips).toHaveLength(2)
    await grips[1].trigger('pointerdown', { button: 0, clientX: 100 })
    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 150 }))
    window.dispatchEvent(new PointerEvent('pointerup', { clientX: 150 }))
    await w.vm.$nextTick()
    expect(w.findAll('col').map((c) => c.attributes('style'))).toEqual(['width: 120px;', 'width: 120px;', 'width: 170px;'])
    await grips[1].trigger('dblclick')
    expect(w.find('col').exists()).toBe(false)
  })

  it('hides errors, marks the best within a group, and colours only when asked', async () => {
    const mk = (cond: string, model: string, v: number) => ({ key: { cond, model }, cells: [{ value: v, text: `${v}% ± 1.0%` }], updated_at: 1, empty: false })
    const w = mount(ViewTable, {
      props: { result: { ...result, row_keys: ['cond', 'model'], rows: [mk('en', 'A1', 91), mk('en', 'B', 97), mk('ja', 'A1', 30), mk('ja', 'B', 20)] }, layoutId: 'p/m' },
      global: { plugins: [createVuetify({ components: vComponents }), createI18n({ legacy: false, locale: 'en', messages: { en } })] },
    })
    const bold = () => w.findAll('td.vt-num').map((td) => td.find('.vt-bold').exists())
    const [error, best, heat] = w.findAll('.vt-toggle')
    expect(bold()).toEqual([false, true, true, false])
    expect(w.find('td.vt-num').text()).toContain('±')
    expect(w.find('td.vt-num').attributes('style')).toBeUndefined()
    await error.trigger('click')
    await best.trigger('click')
    await heat.trigger('click')
    expect(w.find('td.vt-num').text()).toBe('91%')
    expect(w.find('td.vt-num').attributes('title')).toContain('± 1.0%')
    expect(bold()).toEqual([false, false, false, false])
    for (const b of [error, best, heat]) await b.trigger('click')
  })
})
