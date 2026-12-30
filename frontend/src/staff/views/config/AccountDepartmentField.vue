<script setup lang="ts">
import { useId } from 'vue'
import type { useDepartmentOptions } from '@/shared'

const id = useId()
const deptId = defineModel<number>({ required: true })
const props = defineProps<{ label: string; departments: ReturnType<typeof useDepartmentOptions> }>()
const { options, loading, error, load } = props.departments
</script>

<template>
  <div class="flex flex-col gap-[var(--spacer-4)]">
    <label :for="id" class="text-body-sm text-text-secondary">科室<span class="text-[var(--status-error-default)]">*</span></label>
    <button v-if="error" type="button" class="staff-link" @click="load">科室加载失败，点击重试</button>
    <select v-else :id="id" v-model.number="deptId" :aria-label="label" class="ds-input" :disabled="loading">
      <option :value="0" disabled>{{ loading ? '科室加载中…' : '请选择科室' }}</option>
      <option v-for="opt in options" :key="String(opt.id)" :value="opt.id">{{ opt.label }}</option>
    </select>
  </div>
</template>
