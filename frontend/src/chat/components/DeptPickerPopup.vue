<script setup lang="ts">
import { computed, ref } from 'vue'
import { Search, Check, X } from '@lucide/vue'
import { DsPopup } from '@/shared/components'
import type { Department } from '@/shared'

const props = defineProps<{
  show: boolean
  departments: Department[]
  selectedId: number
  locked?: boolean
}>()
const emit = defineEmits<{ 'update:show': [value: boolean], select: [id: number] }>()
const query = ref('')
const filtered = computed(() => props.departments.filter(d => d.name.toLowerCase().includes(query.value.trim().toLowerCase())))
function close() {
  query.value = ''
  emit('update:show', false)
}
</script>

<template>
  <DsPopup v-if="show" :show="show" @update:show="close">
    <section class="care-sheet" role="dialog" aria-label="选择科室" @keydown.esc="close">
      <div class="care-between">
        <h2>选择科室</h2>
        <button class="care-icon" aria-label="关闭科室选择" @click="close"><X :size="22" /></button>
      </div>
      <p v-if="locked" class="care-muted mb-3">切换科室将开启新对话，不会带入原对话记录。</p>
      <label class="care-search">
        <Search :size="20" />
        <input v-model="query" type="search" placeholder="搜索科室">
      </label>
      <button v-for="dept in filtered" :key="dept.id" type="button" class="care-option" :aria-pressed="dept.id === selectedId"
        @click="emit('select', dept.id); close()">
        {{ dept.name }}<Check v-if="dept.id === selectedId" :size="20" />
      </button>
      <p v-if="!filtered.length" class="care-muted py-6">没有匹配的科室</p>
    </section>
  </DsPopup>
</template>
