<script setup lang="ts">
import { type ChatMode } from '@/chat/composables/useChatMode'
defineProps<{ activeMode: ChatMode }>()
defineEmits<{ 'update:mode': [mode: ChatMode] }>()
</script>

<template>
  <nav class="care-tabs" aria-label="患者服务">
    <button :aria-pressed="activeMode === 'chat'" @click="$emit('update:mode', 'chat')">聊天</button>
    <button :aria-pressed="activeMode === 'knowledge'" @click="$emit('update:mode', 'knowledge')">知识库</button>
  </nav>
</template>
