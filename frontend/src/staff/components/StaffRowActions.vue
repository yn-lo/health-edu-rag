<script setup lang="ts">
import { ref } from 'vue'
import { Ellipsis, Pencil, Trash2 } from '@lucide/vue'
import { DsPopup } from '@/shared/components'

defineProps<{ title: string, active: boolean }>()
defineEmits<{ toggle: [], edit: [], remove: [] }>()
const open = ref(false)
</script>

<template>
  <div class="ds-list-item__trailing">
    <button type="button" class="ds-switch" role="switch" :aria-label="'启用' + title" :aria-checked="active" @click="$emit('toggle')">
      <span class="ds-switch__track"><span class="ds-switch__thumb" /></span>
    </button>
    <button type="button" class="ds-list-item__action-btn" :aria-label="title + '的更多操作'" aria-haspopup="dialog" @click="open = true">
      <Ellipsis :size="21" />
    </button>
    <DsPopup v-if="open" v-model:show="open">
      <div role="dialog" :aria-label="title" class="staff-sheet" @keydown.esc="open = false">
        <h3>{{ title }}</h3>
        <div @click="open = false">
          <button class="ds-menu-row" @click="$emit('edit')"><Pencil :size="19" />编辑</button>
          <slot />
          <button class="ds-menu-row staff-urgent" @click="$emit('remove')"><Trash2 :size="19" />删除</button>
          <button class="ds-btn ds-btn--block ds-btn--secondary mt-3">取消</button>
        </div>
      </div>
    </DsPopup>
  </div>
</template>
