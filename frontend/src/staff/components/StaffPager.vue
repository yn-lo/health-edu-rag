<script setup lang="ts">
defineProps<{ page: number, pageSize: number, total: number }>()
const emit = defineEmits<{ change: [page: number] }>()

function change(page: number) {
  emit('change', page)
  window.scrollTo(0, 0)
}
</script>

<template>
  <nav v-if="total > pageSize" class="staff-line mt-3" aria-label="分页">
    <button class="staff-link" :disabled="page <= 1" @click="change(page - 1)">上一页</button>
    <span>第 {{ page }} / {{ Math.ceil(total / pageSize) }} 页 · 共 {{ total }} 条</span>
    <button class="staff-link" :disabled="page * pageSize >= total" @click="change(page + 1)">下一页</button>
  </nav>
</template>
