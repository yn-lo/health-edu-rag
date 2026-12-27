<script setup lang="ts">
import { BookOpen, ChevronDown, ChevronRight } from '@lucide/vue'
import { computed } from 'vue'
import { citedRefs, type CitationProps } from '@/shared/utils/citations'
import type { Reference } from '@/shared/types/chat'

const { content, references = [] } = defineProps<CitationProps>()

const emit = defineEmits<{ open: [source: Reference] }>()

/** 仅展示正文实际引用的文章；未引用的候选不展示 */
const items = computed(() => citedRefs(content, references))
</script>

<template>
  <details v-if="items.length" class="care-sources">
    <summary><BookOpen :size="16" />查看 {{ items.length }} 篇参考资料<ChevronDown :size="16" /></summary>
    <button v-for="(ref, idx) in items" :key="ref.article_id" type="button"
      :data-article-id="String(ref.article_id)" class="ref-card" @click="emit('open', ref)">
      <span class="ref-card__idx">{{ idx + 1 }}</span>
      <span class="grow">{{ ref.article_title }}</span>
      <ChevronRight :size="16" class="shrink-0" />
    </button>
  </details>
</template>
