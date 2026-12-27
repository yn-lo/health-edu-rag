<script setup lang="ts">
import { History } from '@lucide/vue'
import { useRouter } from 'vue-router'
import { BrandLogo } from '@/shared/components'
import { useBrandStore } from '@/stores/brand'
import ReadingSize from '@/shared/components/ReadingSize.vue'

defineEmits<{ openHistory: [] }>()
const brand = useBrandStore()
const router = useRouter()
</script>

<template>
  <header class="care-header care-top">
    <slot name="left">
      <button class="care-logo care-icon" aria-label="关于我们" @click="router.push({ name: 'about-us' })">
        <BrandLogo size="sm" hide-name />
        <span class="care-label">{{ brand.brand.org_name || brand.brand.site_title }}</span>
      </button>
    </slot>
    <slot name="center" />
    <div class="care-tools">
      <ReadingSize />
      <button class="care-icon" aria-label="历史记录" @click="$emit('openHistory')">
        <History :size="21" /><span class="care-label">历史</span>
      </button>
    </div>
  </header>
</template>
