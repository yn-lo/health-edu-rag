<script setup lang="ts">
defineProps<{ stats: { value: number | string, label: string }[] }>()
</script>

<template>
  <dl class="staff-stats">
    <div v-for="stat in stats" :key="stat.label">
      <dt>{{ stat.label }}</dt>
      <dd>{{ stat.value }}</dd>
    </div>
  </dl>
</template>
