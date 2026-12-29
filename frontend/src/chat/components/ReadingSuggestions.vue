<script setup lang="ts">
import { ref, watch } from 'vue'
import { wikiApi, type ArticlePublic } from '@/shared'

const props = defineProps<{ department: number; question: string }>()
defineEmits<{ browse: [] }>()
const articles = ref<ArticlePublic[]>([])
const failed = ref(false)
const PAGE_SIZE = 50
const MAX_LINKS = 2

// 只在本机按标题找阅读入口，避免将病情写入检索 URL。阅读入口不作为已核验的回答引用。
function matchTitle(title: string, question: string) {
  const pairs = new Set(Array.from(title.matchAll(/(?=(\p{L}{2}))/gu), m => m[1]!))
  return [...pairs].filter(pair => question.includes(pair) && !['术前', '术后', '患者', '手术', '什么'].includes(pair)).length
}

watch(() => [props.department, props.question] as const, async ([department, question], _, onCleanup) => {
  let current = true
  onCleanup(() => { current = false })
  articles.value = []
  failed.value = false
  try {
    const page = await wikiApi.listArticles({ department_id: department, page_size: PAGE_SIZE })
    if (current) articles.value = page.items
      .filter(item => item.department_id === department)
      .map(item => ({ item, score: matchTitle(item.title, question) }))
      .filter(({ score }) => score > 0)
      .sort((a, b) => b.score - a.score)
      .slice(0, MAX_LINKS)
      .map(({ item }) => item)
  } catch {
    if (current) failed.value = true
  }
}, { immediate: true })
</script>

<template>
  <aside class="care-source-notice" aria-label="继续了解">
    <p>可以补充具体情况再问，例如手术名称、恢复阶段或想了解的事项。</p>
    <p v-if="failed">暂时无法加载科室文章。</p>
    <p v-else-if="articles.length">可阅读以下科室文章，具体适用范围请看原文。</p>
    <RouterLink v-for="item in articles" :key="item.id" class="care-link block"
      :to="{ name: 'wiki-article', params: { id: item.id }, query: { version: item.version } }">
      {{ item.title }}
    </RouterLink>
    <button type="button" class="care-link" @click="$emit('browse')">浏览知识库</button>
  </aside>
</template>
