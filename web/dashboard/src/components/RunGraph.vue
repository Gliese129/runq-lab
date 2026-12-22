<template>
  <!-- A flow run's graph: one node per step, dashed when its runs are
       earlier ones, a diamond for a join; a step that fills a table sits in
       that table's frame, whose card opens the table. A step of several runs
       draws them: a block per cell (and the node is a stack), a block cut
       in shards, an outline around cells that share a scheduler job.
       `compact` is the same graph as chips, for cards. -->
  <div ref="box" class="graph-scroll">
    <div class="graph" :class="{ compact }" :style="{ width: `${g.width}px`, height: `${g.height}px` }">
      <div v-for="f in frames" :key="'f' + f.id" class="frame" :style="f.style" />
      <svg :width="g.width" :height="g.height" class="lines" aria-hidden="true">
        <defs>
          <marker :id="arrowId" orient="auto" markerWidth="5" markerHeight="5" refX="1" refY="2" overflow="visible">
            <path d="M0 0 L4 2 L0 4 Z" />
          </marker>
        </defs>
        <path v-for="e in g.edges" :key="e.from + '>' + e.to" :d="e.d" :marker-end="`url(#${arrowId})`" :class="{ earlier: byId.get(e.from)?.external, implied: e.implied }" />
      </svg>
      <template v-for="p in g.nodes" :key="p.id">
        <div v-if="p.kind === 'join'" class="join" :style="at(p)" :title="p.id" role="img" :aria-label="`${t('graph.join')} ${p.id}`">
          <span v-if="!compact" class="join-label">{{ t('graph.join') }}</span>
        </div>
        <component
          :is="compact ? 'div' : 'button'" v-else :type="compact ? undefined : 'button'"
          class="node" :class="{ deck: node(p).stacked, earlier: node(p).earlier, on: p.id === selected }" :style="at(p)"
          :title="[node(p).name, node(p).what].filter(Boolean).join(' · ')" :aria-pressed="compact ? undefined : p.id === selected" :data-step="p.id"
          @click="!compact && emit('select', node(p))"
        >
          <StatusGlyph :status="node(p).status" :still="still" />
          <span class="text">
            <span class="name"><span class="label">{{ node(p).name }}</span><span v-if="compact && node(p).short" class="times">{{ node(p).short }}</span></span>
            <StepBlocks v-if="!compact && node(p).groups.length" class="blocks" :groups="node(p).groups" :matrix="node(p).matrix" />
            <span v-if="!compact" class="sub" :class="{ words: node(p).what }">
              <span :style="node(p).lineStatus ? { color: css(node(p).lineStatus!) } : undefined">{{ node(p).line }}</span>
              <span v-for="c in node(p).counts" :key="c.status" class="n" :style="{ color: css(c.status) }">{{ c.n }} {{ STATUS_GLYPH[c.status] }}</span>
            </span>
          </span>
        </component>
      </template>
      <router-link
        v-for="f in frames" :key="'c' + f.id" class="table-card" :style="f.card" :title="f.table.name"
        :to="{ name: 'table', params: { project, tableId: f.table.id }, query: { run: flowRunId } }"
      >
        <span class="swatch" :style="{ background: color }" />
        <span class="label">{{ named ? short.get(f.table.name) : t('graph.cells', { n: f.table.cells }) }}</span><span class="go">↗</span>
      </router-link>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { columns, layoutGraph, type PlacedNode } from '@/utils/graphLayout'
import type { StepNode } from '@/utils/flowGraph'
import { apartNames, tableNames } from '@/utils/flows'
import { STATUS_GLYPH, statusStyle } from './statusGrammar'
import StatusGlyph from './StatusGlyph.vue'
import StepBlocks from './StepBlocks.vue'

const props = withDefaults(defineProps<{
  nodes: StepNode[]
  selected?: string
  /** compact: the step to have in view when the card is too narrow */
  focus?: string
  compact?: boolean
  /** the state may be out of date: nothing pretends to move */
  still?: boolean
  project?: string
  flowRunId?: string
  /** the flow's name: its only table is not named again when it has it */
  flow?: string
  /** the project's colour, on the tables' cards */
  color?: string
}>(), { selected: '', focus: '', compact: false, still: false, project: '', flowRunId: '', flow: '', color: 'currentColor' })
const emit = defineEmits<{ select: [node: StepNode] }>()
const { t } = useI18n()
const arrowId = `arrow-${useId()}`

const FULL = { w: 168, h: 64, join: 28, colGap: 56, rowGap: 24, padX: 4, padY: 12, arrow: 9 }
/** A long flow: narrower nodes, so more of it shows at once. */
const LONG = { ...FULL, w: 144, colGap: 42 }
const SMALL = { w: 0, h: 28, join: 12, colGap: 28, rowGap: 8, padX: 1, padY: 2, arrow: 7 }
/** A step that draws its runs: wider for the blocks, taller by their row. */
const MANY = { w: 32, h: 14 }
/** Room a table's frame takes around its node: the card straddles its top. */
const FRAME = { side: 16, top: 16, bottom: 16, card: 36, over: 8 }

/** A chip is as wide as its text (measured; estimated without a canvas). */
const ruler = typeof document === 'undefined' ? null : document.createElement('canvas').getContext?.('2d') ?? null
function chipWidth(n: StepNode): number {
  const text = n.name + (n.short ? `  ${n.short}` : '')
  let w = text.length * 7.6
  if (ruler) {
    ruler.font = `14px ${getComputedStyle(document.body).fontFamily}`
    w = ruler.measureText(text).width
  }
  return Math.ceil(Math.min(210, w + 46))
}

const byId = computed(() => new Map(props.nodes.map((n) => [n.id, n])))
const node = (p: { id: string }) => byId.value.get(p.id)!
const m = computed(() => {
  if (props.compact) return SMALL
  const steps = columns(props.nodes.map((n) => n.id), props.nodes.flatMap((n) => n.upstream.map((from) => ({ from, to: n.id }))))
  return Math.max(0, ...steps.values()) > 4 ? LONG : FULL
})
const g = computed(() => layoutGraph(
  props.nodes.map((n) => {
    if (n.kind === 'join') return { id: n.id, kind: 'join' as const, w: m.value.join, h: m.value.join, padBottom: props.compact ? 0 : 20 }
    const framed = !props.compact && !!n.table
    const many = !props.compact && n.groups.length > 0
    const lines = 11 * ((n.matrix?.length ?? 1) - 1)
    return {
      id: n.id, kind: 'run' as const, w: props.compact ? chipWidth(n) : (framed ? FULL.w : m.value.w) + (many ? MANY.w : 0), h: m.value.h + (many ? MANY.h + lines : 0),
      padTop: framed ? FRAME.top + FRAME.card - 8 : 0, padBottom: framed ? FRAME.bottom : n.stacked ? 4 : 0, padSide: framed ? FRAME.side + FRAME.over : 0,
    }
  }),
  props.nodes.flatMap((n) => n.upstream.map((from) => ({ from, to: n.id }))),
  { colGap: m.value.colGap, rowGap: m.value.rowGap, padX: m.value.padX, padY: m.value.padY, arrow: m.value.arrow, mainOnly: props.compact },
))
const px = (o: Record<string, number>) => Object.fromEntries(Object.entries(o).map(([k, v]) => [k, `${v}px`]))
const at = (p: PlacedNode) => px({ left: p.x, top: p.y, width: p.w, height: p.h })
const css = (status: string) => statusStyle('task', status).css

const frames = computed(() => (props.compact ? [] : g.value.nodes.flatMap((p) => {
  const table = node(p).table
  if (!table) return []
  const left = p.x - FRAME.side, width = p.w + 2 * FRAME.side
  return [{
    id: p.id, table,
    style: px({ left, top: p.y - FRAME.top, width, height: p.h + FRAME.top + FRAME.bottom }),
    card: px({ left: left - FRAME.over, top: p.y - FRAME.top - FRAME.card + 8, width: width + 2 * FRAME.over, height: FRAME.card }),
  }]
})))

const named = computed(() => {
  const tables = new Map(frames.value.map((f) => [f.table.id, f.table.name]))
  return tableNames(props.flow, [...tables.values()]).length > 0
})
const short = computed(() => apartNames(frames.value.map((f) => f.table.name)))

// A long flow scrolls inside its card: bring the selected step into view.
const box = ref<HTMLElement | null>(null)
function reveal() {
  const el = box.value, p = g.value.nodes.find((n) => n.id === (props.selected || props.focus))
  if (!el || !p) return
  if (p.x < el.scrollLeft || p.x + p.w > el.scrollLeft + el.clientWidth) el.scrollLeft = p.x + p.w / 2 - el.clientWidth / 2
}
onMounted(() => nextTick(reveal))
watch(() => props.selected || props.focus, () => nextTick(reveal))
</script>

<style scoped>
.graph-scroll { overflow-x: auto; overflow-y: hidden; }
.graph { position: relative; }
.lines { position: absolute; inset: 0; overflow: visible; }
.lines path { fill: none; stroke: rgb(var(--v-theme-neutral)); stroke-width: 2; stroke-linecap: round; stroke-linejoin: round; }
.lines path.earlier { stroke-dasharray: 6 6; }
/* a dependency the main line already says: there, but not in the way */
.lines path.implied { stroke-width: 1.5; stroke: rgb(var(--v-theme-neutral), 0.6); }
.lines marker path { fill: rgb(var(--v-theme-neutral)); stroke: none; }
.frame {
  position: absolute; box-sizing: border-box; border-radius: 10px;
  border: 1.5px dashed rgb(var(--v-theme-neutral), 0.65); background: rgb(var(--v-theme-on-surface), 0.02);
}
.node {
  position: absolute; box-sizing: border-box; display: flex; align-items: center; gap: 8px; padding: 8px 12px;
  text-align: left; font-size: var(--fs-meta); line-height: 18px; cursor: pointer;
  color: rgb(var(--v-theme-on-surface)); background: rgb(var(--v-theme-surface));
  border: 1px solid rgb(var(--v-theme-outline-variant)); border-radius: var(--radius-lg);
  transition: border-color var(--dur-fast) var(--ease);
}
.node:hover { border-color: rgb(var(--v-theme-on-surface), 0.4); }
.node:focus-visible { outline: 2px solid rgb(var(--v-theme-primary)); outline-offset: 2px; }
/* several cells: a second card peeks out behind */
.node.deck { box-shadow: 4px 4px 0 -1px rgb(var(--v-theme-surface)), 4px 4px 0 0 rgb(var(--v-theme-outline-variant)); }
.node.earlier { border-style: dashed; border-color: rgb(var(--v-theme-neutral), 0.65); color: rgb(var(--v-theme-on-surface-variant)); }
.node.on { border: 1.5px solid rgb(var(--v-theme-primary)); }
.text { flex: 1; min-width: 0; }
.name { display: flex; gap: 5px; min-width: 0; }
.label { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.times { flex: none; color: rgb(var(--v-theme-on-surface-variant)); }
.node.on .label { font-weight: 500; }
.sub {
  display: block; min-height: 18px; font-family: var(--font-mono); font-size: var(--fs-micro); font-variant-numeric: tabular-nums;
  color: rgb(var(--v-theme-on-surface-variant)); overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.sub.words { font-family: inherit; }
.sub .n { margin-left: 7px; }
.blocks { margin: 3px 0; }
.join { position: absolute; }
.join::before { content: ''; position: absolute; inset: 0; background: rgb(var(--v-theme-neutral)); clip-path: polygon(50% 0, 100% 50%, 50% 100%, 0 50%); }
.join-label {
  position: absolute; top: calc(100% + 4px); left: 50%; transform: translateX(-50%); white-space: nowrap;
  font-size: var(--fs-micro); line-height: 16px; color: rgb(var(--v-theme-on-surface-variant));
}
.table-card {
  position: absolute; box-sizing: border-box; display: flex; align-items: center; gap: 6px; padding: 0 10px;
  font-size: var(--fs-meta); font-weight: 500; white-space: nowrap; text-decoration: none; color: rgb(var(--v-theme-on-surface));
  background: rgb(var(--v-theme-surface)); border: 1px solid rgb(var(--v-theme-neutral), 0.65); border-radius: var(--radius-lg);
}
.table-card:hover { border-color: rgb(var(--v-theme-on-surface), 0.5); }
.swatch { flex: none; width: 10px; height: 10px; border-radius: 2px; }
.go { flex: none; margin-left: auto; }
.compact .node { padding: 0 10px; gap: 5px; cursor: inherit; font-size: var(--fs-meta); border-radius: var(--radius); }
.compact .node:hover { border-color: rgb(var(--v-theme-outline-variant)); }
.compact .node.deck { box-shadow: 3px 3px 0 -1px rgb(var(--v-theme-surface)), 3px 3px 0 0 rgb(var(--v-theme-outline-variant)); }
.compact .lines path { stroke-width: 1.5; }
</style>
