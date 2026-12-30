<script setup lang="ts">
import { onMounted, useTemplateRef } from 'vue'
import { CircleAlert } from '@lucide/vue'

defineProps<{ message: string }>()
const alert = useTemplateRef('alert')
onMounted(() => alert.value!.scrollIntoView({ block: 'nearest' }))
</script>

<template>
  <div ref="alert" class="ds-alert ds-alert--error" role="alert">
    <CircleAlert class="icon" />
    <span>{{ message }}</span>
  </div>
</template>
