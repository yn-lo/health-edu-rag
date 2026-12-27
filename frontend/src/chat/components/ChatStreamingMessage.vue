<script setup lang="ts">
defineProps<{ label: string }>()
</script>

<template>
  <div class="chat-row care-thinking" role="status">
    {{ label }}<span class="thinking-dot" /><span class="thinking-dot" /><span class="thinking-dot" />
  </div>
</template>
