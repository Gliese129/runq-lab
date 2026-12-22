<template>
  <div class="nothing">
    <ChibiMascot :size="64" mood="sad" />
    <div>{{ t('common.page_not_found') }}</div>
    <router-link :to="{ name: 'overview' }">{{ t('nav.overview') }}</router-link>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import ChibiMascot from '@/components/ChibiMascot.vue'

const { t } = useI18n()
</script>
