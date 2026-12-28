<script setup lang="ts">
/**
 * DsSwitchRow — 表单「启用/开关」行（label + ds-switch）
 * 复用点：SafetyRule / SensitiveWord / PromptTemplate / Department 等配置表单
 */
withDefaults(defineProps<{
  label?: string
  hint?: string
  modelValue: boolean
}>(), {
  label: '启用',
})

defineEmits<{ 'update:modelValue': [value: boolean] }>()
</script>

<template>
  <label class="ds-switch-row flex items-center justify-between gap-4">
    <span class="grow">{{ label }}<small v-if="hint" class="staff-meta">{{ hint }}</small></span>
    <span class="ds-switch">
      <input
        type="checkbox"
        :aria-label="label"
        class="ds-switch__input"
        :checked="modelValue"
        @change="$emit('update:modelValue', ($event.target as HTMLInputElement).checked)"
      >
      <span class="ds-switch__track"><span class="ds-switch__thumb" /></span>
    </span>
  </label>
</template>
