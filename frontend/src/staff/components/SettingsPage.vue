<script setup lang="ts">
import { useRouter } from 'vue-router'
import { AppHeader } from '@/shared/components'

defineProps<{ title: string, loading: boolean, loaded: boolean }>()
defineEmits<{ retry: [] }>()
const router = useRouter()
</script>

<template>
  <main class="mx-auto min-h-screen min-h-dvh max-w-[480px] bg-[var(--bg-base-default)] pb-24">
    <AppHeader :title="title" @back="router.back" />
    <div v-if="loading" class="staff-state" role="status">读取设置中…</div>
    <div v-else-if="!loaded" role="alert" class="staff-state">
      设置加载失败
      <button class="ds-btn ds-btn--secondary" @click="$emit('retry')">重新加载</button>
    </div>
    <slot v-else />
  </main>
</template>
