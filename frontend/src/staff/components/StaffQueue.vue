<script setup lang="ts">
import { Inbox, RefreshCw } from '@lucide/vue'
import StaffPager from './StaffPager.vue'

defineProps<{
  loading: boolean
  failed: boolean
  total: number
  page: number
  pageSize: number
  empty: string
}>()
defineEmits<{ retry: [], change: [page: number] }>()
</script>

<template>
  <div v-if="loading" class="staff-state" role="status">正在加载…</div>
  <div v-else-if="failed" role="alert" class="staff-state">
    列表加载失败
    <button class="ds-btn ds-btn--secondary" @click="$emit('retry')">重新加载</button>
  </div>
  <div v-else-if="!total" class="staff-state staff-panel">
    <span class="staff-icon"><Inbox :size="19" /></span>{{ empty }}
    <button class="staff-link" @click="$emit('retry')">刷新列表</button>
  </div>
  <template v-else>
    <div class="staff-line staff-queue-title">
      <span>共 {{ total }} 条</span>
      <button class="staff-link" @click="$emit('retry')"><RefreshCw :size="15" />刷新列表</button>
    </div>
    <slot />
    <StaffPager v-bind="{ page, pageSize, total }" @change="$emit('change', $event)" />
  </template>
</template>
