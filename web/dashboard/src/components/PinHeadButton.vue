<template>
  <v-btn
    size="small" variant="text" icon :aria-pressed="stickyHead" :color="stickyHead ? undefined : 'on-surface-variant'"
    :title="t(stickyHead ? 'views.unpin_head' : 'views.pin_head')" :aria-label="t('views.pin_head')" @click="stickyHead = !stickyHead"
  >
    <v-icon size="18">{{ stickyHead ? 'mdi-pin' : 'mdi-pin-outline' }}</v-icon>
  </v-btn>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { usePreferences } from '@/composables/usePreferences'

const { t } = useI18n()
const { stickyHead } = usePreferences()
</script>
