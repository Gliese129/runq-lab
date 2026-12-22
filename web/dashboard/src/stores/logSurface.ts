import { defineStore } from 'pinia'
import { ref, reactive } from 'vue'
import type { ProcessorToggles, PreDrainRule } from '@/utils/logProcessors'
import { DEFAULT_PRE_DRAIN_RULES } from '@/utils/logProcessors'

export const useLogSurfaceStore = defineStore('logSurface', () => {
  const processors = reactive<ProcessorToggles>({
    crFolder: true,
    tracebackFold: true,
    levelColoring: true,
    metricHighlight: true,
    rankColoring: true,
  })
  const preDrainRules = ref<PreDrainRule[]>(
    DEFAULT_PRE_DRAIN_RULES.map(r => ({ ...r })),
  )

  function toggleProcessor(name: string) {
    const key = name as keyof ProcessorToggles
    if (key in processors) {
      processors[key] = !processors[key]
    }
  }

  function addRule(rule: PreDrainRule) {
    preDrainRules.value.push(rule)
  }

  function updateRule(index: number, rule: PreDrainRule) {
    if (index >= 0 && index < preDrainRules.value.length) {
      preDrainRules.value[index] = rule
    }
  }

  function removeRule(index: number) {
    preDrainRules.value.splice(index, 1)
  }

  function toggleRule(index: number) {
    if (index >= 0 && index < preDrainRules.value.length) {
      preDrainRules.value[index].enabled = !preDrainRules.value[index].enabled
    }
  }

  function $reset() {
    Object.assign(processors, {
      crFolder: true,
      tracebackFold: true,
      levelColoring: true,
      metricHighlight: true,
      rankColoring: true,
    })
    preDrainRules.value = DEFAULT_PRE_DRAIN_RULES.map(r => ({ ...r }))
  }

  return {
    processors, preDrainRules,
    toggleProcessor,
    addRule, updateRule, removeRule, toggleRule,
    $reset,
  }
})
