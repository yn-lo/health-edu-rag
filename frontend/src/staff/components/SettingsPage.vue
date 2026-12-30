<script setup lang="ts">
import { usePageBack } from '@/shared/composables/usePageBack'
import { AppHeader } from '@/shared/components'

defineProps<{ title: string, loading: boolean, loaded: boolean, saving: boolean, disabled?: boolean, updatedAt: string }>()
defineEmits<{ retry: [], save: [] }>()
const { goBack } = usePageBack('/staff/profile/config')
</script>

<template>
  <main class="staff-page">
    <AppHeader :title="title" @back="goBack" />
    <div v-if="loading" class="staff-state" role="status">读取设置中…</div>
    <div v-else-if="!loaded" role="alert" class="staff-state">
      设置加载失败
      <button class="ds-btn ds-btn--secondary" @click="$emit('retry')">重新加载</button>
    </div>
    <template v-else>
      <div class="staff-content"><slot /></div>
      <footer class="staff-save">
        <span v-if="updatedAt && !updatedAt.startsWith('0001-01-01')" class="text-body-xs text-text-tertiary">上次更新<br>{{ updatedAt.slice(0, 19).replace('T', ' ') }}</span>
        <span v-else class="text-body-xs text-text-tertiary">尚未更新</span>
        <button class="ds-btn ds-btn--primary" :disabled="saving || disabled" @click="$emit('save')">
          {{ saving ? '保存中…' : '保存' }}
        </button>
      </footer>
    </template>
  </main>
</template>
