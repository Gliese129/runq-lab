<template>
  <!-- Holds a table whose header can stay in view (one choice for every
       results table, remembered in this browser). A table that fits sticks
       to the page; a wider one scrolls inside its own box. The table's th
       read --head-top. -->
  <div ref="box" class="head-box" :class="!stickyHead ? 'loose' : wide ? 'inner' : 'page'"><slot /></div>
</template>

<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { usePreferences } from '@/composables/usePreferences'

const { stickyHead } = usePreferences()
const box = ref<HTMLElement>()
const wide = ref(false)
let ro: ResizeObserver | undefined
function measure() {
  const table = box.value?.querySelector('table')
  wide.value = !!table && table.offsetWidth > box.value!.clientWidth + 1
}
onMounted(() => {
  measure()
  const table = box.value?.querySelector('table')
  if (typeof ResizeObserver === 'undefined' || !table) return
  ro = new ResizeObserver(measure)
  ro.observe(box.value!)
  ro.observe(table)
})
onBeforeUnmount(() => ro?.disconnect())
</script>

<style scoped>
.head-box { --head-top: 0px; }
.head-box.loose { overflow-x: auto; }
.head-box.inner { overflow: auto; max-height: 75vh; }
.head-box.page { --head-top: var(--v-layout-top, 0px); }
.head-box:not(.loose) :slotted(th) { position: sticky; top: var(--head-top); z-index: 2; }
</style>
