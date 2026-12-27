<script setup lang="ts">
/** 配置页分类筛选下拉（含「全部」选项） */
defineProps<{
  modelValue: string
  options: { value: string; label: string }[]
}>()
const emit = defineEmits<{
  (e: 'update:modelValue', value: string): void
  (e: 'change'): void
}>()
</script>

<template>
  <select
    class="ds-input staff-category" aria-label="分类"
    :value="modelValue"
    @change="emit('update:modelValue', ($event.target as HTMLSelectElement).value); emit('change')"
  >
    <option value="all">全部分类</option>
    <option v-for="opt in options.slice(1)" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
  </select>
</template>
