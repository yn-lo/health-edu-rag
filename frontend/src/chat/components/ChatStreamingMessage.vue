<script setup lang="ts">
import { Sparkles } from '@lucide/vue'

defineProps<{ label: string }>()
</script>

<template>
  <div class="chat-row chat-row--ai">
    <div class="ds-avatar ds-avatar--brand mt-[var(--spacer-4)]">
      <Sparkles :size="14" />
    </div>
    <div class="flex-1 min-w-0">
      <div class="chat-assistant-name">
        <span class="font-medium text-text">健康助手</span>
        <span class="chat-time">{{ label }}</span>
      </div>

      <!-- 思考中：3-dot pulse -->
      <div class="ds-bubble ds-bubble--ai">
        <div class="flex items-center gap-[var(--spacer-6)]">
          <span class="thinking-dot" />
          <span class="thinking-dot" />
          <span class="thinking-dot" />
        </div>
      </div>

    </div>
  </div>
</template>
