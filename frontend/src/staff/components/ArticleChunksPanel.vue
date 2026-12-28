<script setup lang="ts">
import { computed, ref } from 'vue'
import { ChevronDown, Layers, RefreshCw } from '@lucide/vue'
import { stripHtml, fmtDateTime } from '@/shared'
import type { ArticleChunk } from '@/shared'

const props = defineProps<{
  chunks: ArticleChunk[]
  loading: boolean
  revectorizing: boolean
}>()

const emit = defineEmits<{ revectorize: [] }>()

const expanded = ref(false)
const expandedChunkId = ref<number | null>(null)

/** 切片最后生成时间（取首片 created_at 作为代理） */
const createdAt = computed(() => props.chunks[0]?.created_at ?? '')
</script>

<template>
  <section>
    <div class="staff-line">
      <h2 class="staff-group-title"><Layers :size="18" />切片状态</h2>
      <button class="staff-link" :disabled="revectorizing" @click="emit('revectorize')">
        <RefreshCw :size="15" :class="{ 'animate-spin': revectorizing }" />重新切片
      </button>
    </div>
    <div class="staff-panel">
      <p v-if="loading" class="staff-state">加载中…</p>
      <p v-else-if="!chunks.length" class="staff-warning p-4">暂无切片，向量化可能失败，可尝试重新切片。</p>
      <button v-else class="staff-row" :aria-expanded="expanded" @click="expanded = !expanded">
        <span class="grow">共 {{ chunks.length }} 片 · 版本 v{{ chunks[0]?.version }}
          <small v-if="createdAt">生成于 {{ fmtDateTime(createdAt) }}</small>
        </span>
        <ChevronDown :size="18" :class="{ 'rotate-180': expanded }" />
      </button>
      <template v-if="expanded">
        <button v-for="chunk in chunks" :key="chunk.id" class="staff-row"
          :aria-expanded="expandedChunkId === chunk.id" @click="expandedChunkId = expandedChunkId === chunk.id ? null : chunk.id">
          <span class="staff-icon">{{ chunk.chunk_index + 1 }}</span>
          <span class="min-w-0">
            <small>{{ chunk.content_hash.slice(0, 8) }}</small>
            <span class="text-body-sm" :class="{ 'line-clamp-2': expandedChunkId !== chunk.id }">{{ stripHtml(chunk.content) }}</span>
          </span>
        </button>
      </template>
    </div>
  </section>
</template>
