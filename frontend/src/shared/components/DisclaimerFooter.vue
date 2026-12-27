<script setup lang="ts">
import { ref } from 'vue'
import ConsentNotice from './ConsentNotice.vue'

const showNotice = ref(false)
</script>

<template>
  <div class="care-disclaimer">
    <button type="button" aria-label="服务边界与使用须知" @click="showNotice = true">
      AI 回答仅供参考，不能替代诊疗<span class="care-label"> · 须知</span>
    </button>
    <ConsentNotice v-model:show="showNotice" />
  </div>
</template>
