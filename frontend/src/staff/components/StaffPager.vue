<script setup lang="ts">
defineProps<{ page: number, pageSize: number, total: number }>()
defineEmits<{ change: [page: number] }>()
</script>

<template>
  <nav v-if="total > pageSize" class="staff-line" aria-label="分页">
    <button class="staff-link" :disabled="page <= 1" @click="$emit('change', page - 1)">上一页</button>
    <span>第 {{ page }} / {{ Math.ceil(total / pageSize) }} 页 · 共 {{ total }} 条</span>
    <button class="staff-link" :disabled="page * pageSize >= total" @click="$emit('change', page + 1)">下一页</button>
  </nav>
</template>
