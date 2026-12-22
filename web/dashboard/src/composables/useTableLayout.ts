import { computed, onBeforeUnmount, ref, type Ref } from 'vue'
import { inOrder, moved } from '@/utils/regroup'
import { usePreferences } from './usePreferences'

const MIN = 40
/** A column that was not there when the widths were set. */
const FALLBACK = 120

const gap = (b: DOMRect, e: PointerEvent) => Math.max(b.left - e.clientX, e.clientX - b.right, 0)

/** How a reader arranged a results table: the order of its grouping columns
 *  (dragged in GroupBar) and the width of each column (dragged by its right
 *  edge), remembered per table in this browser. Until a width is dragged the
 *  table lays itself out; from then on every column keeps its own. */
export function useTableLayout(o: {
  id: () => string
  table: Ref<HTMLTableElement | undefined>
  /** every column, left to right, one per cell of a body row */
  columns: () => string[]
  /** the grouping columns, as the table's maker ordered them */
  keys: () => string[]
}) {
  const { getTableLayout, setTableLayout } = usePreferences()
  const saved = computed(() => getTableLayout(o.id()))
  const order = computed(() => inOrder(o.keys(), saved.value.order))
  const reordered = computed(() => order.value.some((k, i) => k !== o.keys()[i]))

  // ── widths ──
  const live = ref<Record<string, number> | null>(null) // while dragging
  const widths = computed(() => live.value ?? saved.value.widths ?? null)
  const widthOf = (c: string) => (widths.value ? widths.value[c] ?? FALLBACK : null)
  const tableStyle = computed(() => (widths.value
    ? { tableLayout: 'fixed' as const, width: `${o.columns().reduce((n, c) => n + widthOf(c)!, 0)}px` } : {}))
  let stop: (() => void) | undefined
  function startResize(col: string, e: PointerEvent) {
    if (e.button !== 0) return
    e.preventDefault()
    e.stopPropagation()
    const cols = o.columns()
    const row = [...o.table.value?.querySelectorAll('tbody tr') ?? []].find((r) => r.children.length === cols.length)
    const base: Record<string, number> = { ...saved.value.widths }
    if (!saved.value.widths) cols.forEach((c, i) => { base[c] = Math.ceil(row?.children[i]?.getBoundingClientRect().width ?? 0) || FALLBACK })
    const from = base[col] ?? FALLBACK, x0 = e.clientX
    const move = (ev: PointerEvent) => { live.value = { ...base, [col]: Math.max(MIN, Math.round(from + ev.clientX - x0)) } }
    const end = () => {
      stop?.()
      if (live.value) setTableLayout(o.id(), { ...saved.value, widths: live.value })
      live.value = null
    }
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', end)
    window.addEventListener('pointercancel', end)
    stop = () => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', end)
      window.removeEventListener('pointercancel', end)
      stop = undefined
    }
  }
  onBeforeUnmount(() => stop?.())
  const autoWidths = () => setTableLayout(o.id(), { ...saved.value, widths: undefined })

  // ── order ──
  const dragged = ref('')
  const over = ref<{ key: string; after: boolean } | null>(null)
  let stopDrag: (() => void) | undefined
  /** Drag a key of the bar: past the middle of another, it lands on that
   *  side of it. (Pointer events: the browser's own drag and drop does not
   *  do touch, nor buttons everywhere.) */
  function dragKey(key: string, e: PointerEvent) {
    const bar = (e.currentTarget as HTMLElement).parentElement
    if (e.button !== 0 || !bar) return
    const x0 = e.clientX, y0 = e.clientY
    const move = (ev: PointerEvent) => {
      if (!dragged.value && Math.hypot(ev.clientX - x0, ev.clientY - y0) < 4) return
      dragged.value = key
      const boxes = [...bar.querySelectorAll<HTMLElement>('[data-key]')].map((el) => ({ key: el.dataset.key!, box: el.getBoundingClientRect() }))
      const row = boxes.filter(({ box }) => ev.clientY >= box.top - 8 && ev.clientY <= box.bottom + 8)
      const near = (row.length ? row : boxes).reduce((x, y) => (gap(y.box, ev) < gap(x.box, ev) ? y : x))
      over.value = near.key === key ? null : { key: near.key, after: ev.clientX > near.box.left + near.box.width / 2 }
    }
    const end = (ev: PointerEvent) => {
      stopDrag?.()
      if (ev.type === 'pointerup' && dragged.value && over.value) {
        setTableLayout(o.id(), { ...saved.value, order: moved(order.value, dragged.value, over.value.key, over.value.after) })
      }
      dragged.value = ''
      over.value = null
    }
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', end)
    window.addEventListener('pointercancel', end)
    stopDrag = () => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', end)
      window.removeEventListener('pointercancel', end)
      stopDrag = undefined
    }
  }
  onBeforeUnmount(() => stopDrag?.())
  /** One place out or in, for the keyboard. */
  function nudge(key: string, by: 1 | -1) {
    const at = order.value.indexOf(key), beside = order.value[at + by]
    if (beside) setTableLayout(o.id(), { ...saved.value, order: moved(order.value, key, beside, by > 0) })
  }
  const dropClass = (key: string) => (over.value?.key === key ? (over.value.after ? 'drop-after' : 'drop-before') : '')

  const changed = computed(() => reordered.value || !!saved.value.widths)
  const reset = () => setTableLayout(o.id(), {})
  return { order, reordered, widths, widthOf, tableStyle, startResize, autoWidths, dragged, nudge, dragKey, dropClass, changed, reset }
}
