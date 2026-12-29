<script setup lang="ts">
import { computed, useTemplateRef } from 'vue'
import { AlertTriangle } from '@lucide/vue'
import { fmtCompact, fmtDate, stripHtml, type ArticleDetail } from '@/shared'
import ArticleBody from './ArticleBody.vue'

type ReadingArticle = Pick<ArticleDetail, 'title' | 'summary' | 'applicable_population' | 'content'> &
  Partial<Pick<ArticleDetail, 'cover_url' | 'department_name' | 'author_name' | 'published_at' | 'view_count'>>

const props = defineProps<{ article: ReadingArticle }>()
defineEmits<{ coverLoad: [] }>()
const body = useTemplateRef('body')
defineExpose({ readText: () => props.article.title + '。' + body.value!.innerText })

const CHARS_PER_MINUTE = 300
const readTimeMinutes = computed(() => {
  const text = stripHtml(props.article.content).replace(/\s+/g, '')
  return Math.max(1, Math.ceil(text.length / CHARS_PER_MINUTE))
})
</script>

<template>
  <article class="article-reading">
    <img v-if="article.cover_url" class="care-cover" :src="article.cover_url" :alt="article.title" @load="$emit('coverLoad')">
    <h2>{{ article.title }}</h2>
    <div class="care-entry-meta">
      <span v-if="article.department_name">{{ article.department_name }}</span>
      <span v-if="article.author_name">{{ article.author_name }}</span>
      <time v-if="article.published_at" :datetime="article.published_at">{{ fmtDate(article.published_at) }}</time>
      <span>约 {{ readTimeMinutes }} 分钟</span>
      <span v-if="article.view_count">{{ fmtCompact(article.view_count) }} 次阅读</span>
    </div>
    <div ref="body">
      <aside v-if="article.applicable_population || article.summary">
        <p v-if="article.applicable_population">适用人群 {{ article.applicable_population }}</p>
        <p v-if="article.summary">{{ article.summary }}</p>
      </aside>
      <ArticleBody :content="article.content" />
    </div>
    <p class="care-article-note"><AlertTriangle :size="18" />以上内容仅供参考，不作为医疗建议。如有疑问，请咨询您的医护人员。</p>
  </article>
</template>
