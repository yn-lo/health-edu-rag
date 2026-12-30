<script setup lang="ts">
import { computed, onMounted, ref, useTemplateRef } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { wikiApi, type ArticleStaff } from '@/shared'
import { errmsg } from '@/shared/api/client'
import { AppHeader } from '@/shared/components'
import ArticleReader from '@/staff/components/ArticleReader.vue'
import ArticleChunksPanel from '@/staff/components/ArticleChunksPanel.vue'

const props = defineProps<{ readOnlyArticle?: ArticleStaff }>()
const route = useRoute()
const router = useRouter()
const articleId = Number(route.params.id)
const readOnlyList = window.history.state?.readOnlyList
const readOnly = Boolean(props.readOnlyArticle || readOnlyList)
const article = ref<ArticleStaff>()
const chunks = useTemplateRef('chunks')
const showChunks = computed(() => !readOnly && article.value?.status === 'published')
const failure = ref('')

function back() {
  if (window.history.state?.back) router.back()
  else router.replace({ name: 'staff-articles', query: route.query })
}

async function load() {
  failure.value = ''
  try {
    if (readOnly) {
      const item = props.readOnlyArticle ?? (await wikiApi.listMyArticles(readOnlyList)).items.find(a => a.id === articleId)
      if (!item) {
        failure.value = '文章列表已变更，请返回知识库重新选择'
        return
      }
      article.value = { ...item, content: '', review_comment: null }
    } else {
      article.value = await wikiApi.getMyArticle(articleId)
    }
  } catch (e) {
    failure.value = errmsg(e, '无法读取文章正文，请重试')
  }
}

function goToChunks() {
  chunks.value!.focus({ preventScroll: true })
  chunks.value!.scrollIntoView()
}

onMounted(load)
</script>

<template>
  <main class="staff-page">
    <AppHeader title="文章详情" @back="back">
      <template #right>
        <button v-if="showChunks" class="staff-link px-2" @click="goToChunks">切片</button>
        <button v-if="article && !readOnly && article.status !== 'archived'" class="staff-link" @click="router.push({ name: 'staff-article-edit', params: { id: articleId } })">
          编辑文章
        </button>
      </template>
    </AppHeader>
    <div v-if="failure" class="staff-state" role="alert">
      {{ failure }}
      <button class="staff-link" @click="load">重新加载</button>
    </div>
    <p v-else-if="!article" class="staff-state" role="status">正在读取正文…</p>
    <ArticleReader v-else :article="article">
      <section v-if="showChunks" ref="chunks" class="staff-chunks" aria-label="切片检查" tabindex="-1">
        <ArticleChunksPanel :article-id="articleId" />
      </section>
    </ArticleReader>
  </main>
</template>
