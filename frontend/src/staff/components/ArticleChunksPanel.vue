<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ChevronDown, Layers, RefreshCw } from '@lucide/vue'
import { wikiApi, fmtDateTime, type ArticleChunk } from '@/shared'
import { errmsg } from '@/shared/api/client'
import { useDsDialog, useDsToast } from '@/shared/composables'

const props = defineProps<{ articleId: number }>()
const { showConfirmDialog } = useDsDialog()
const { showSuccessToast, showFailToast } = useDsToast()
const chunks = ref<ArticleChunk[]>([])
const loading = ref(true)
const failed = ref(false)
const revectorizing = ref(false)
const expanded = ref(false)
const expandedChunkId = ref<number | null>(null)

async function loadChunks() {
  loading.value = true
  failed.value = false
  expandedChunkId.value = null
  try {
    const result = await wikiApi.listArticleChunks(props.articleId)
    chunks.value = result.items
  } catch {
    failed.value = true
  } finally {
    loading.value = false
  }
}

async function revectorize() {
  try {
    await showConfirmDialog({
      title: '重新切片',
      message: '将为已发布正文重新生成切片和向量，确认继续吗？',
      confirmButtonText: '重新切片',
      cancelButtonText: '取消',
    })
  } catch (e) {
    if (e === 'cancel') return
    throw e
  }
  revectorizing.value = true
  try {
    await wikiApi.revectorizeArticle(props.articleId)
    showSuccessToast('重新切片任务已提交，请稍后刷新查看')
  } catch (e) {
    showFailToast(errmsg(e, '重新切片任务提交失败'))
  } finally {
    revectorizing.value = false
  }
}

onMounted(loadChunks)
</script>

<template>
  <div class="staff-line">
    <h2 class="staff-group-title"><Layers :size="18" />切片检查</h2>
    <button v-if="!failed" class="staff-link" :disabled="loading || revectorizing" @click="loadChunks">
      <RefreshCw :size="15" :class="{ 'animate-spin': loading }" />刷新
    </button>
  </div>
  <div class="staff-panel">
    <p v-if="loading" class="staff-state" role="status">正在加载切片…</p>
    <div v-else-if="failed" class="staff-state" role="alert">
      切片加载失败
      <button class="staff-link" @click="loadChunks">重试</button>
    </div>
    <p v-else-if="!chunks.length" class="staff-warning p-4">暂无切片。刚发布的文章可能仍在处理中，请稍后刷新。</p>
    <template v-else>
      <button class="staff-row" :aria-expanded="expanded" @click="expanded = !expanded">
        <span class="grow">共 {{ chunks.length }} 片 · 版本 v{{ chunks[0]!.version }}
          <small>生成于 {{ fmtDateTime(chunks[0]!.created_at) }}</small>
        </span>
        <ChevronDown :size="18" :class="{ 'rotate-180': expanded }" />
      </button>
      <template v-if="expanded">
        <button v-for="chunk in chunks" :key="chunk.id" class="staff-row"
          :aria-expanded="expandedChunkId === chunk.id" @click="expandedChunkId = expandedChunkId === chunk.id ? null : chunk.id">
          <span class="staff-icon">{{ chunk.chunk_index + 1 }}</span>
          <span class="min-w-0">
            <small>{{ chunk.content_hash.slice(0, 8) }}</small>
            <span class="text-body-sm whitespace-pre-wrap" :class="{ 'line-clamp-2': expandedChunkId !== chunk.id }">{{ chunk.content }}</span>
          </span>
        </button>
      </template>
    </template>
  </div>
  <button v-if="!loading && !failed" class="staff-link ml-auto" :disabled="revectorizing" @click="revectorize">
    {{ revectorizing ? '提交中…' : '重新切片' }}
  </button>
</template>
