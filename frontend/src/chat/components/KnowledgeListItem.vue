<script lang="ts">
import MarkdownIt from 'markdown-it'

const md = new MarkdownIt({ html: false })
</script>

<script setup lang="ts">
import { computed } from 'vue'
import { fmtShortDate, type ArticlePublic } from '@/shared'

const props = defineProps<{ article: ArticlePublic }>()
const summary = computed(() => {
  if (!props.article.summary) return ''
  return md.render(props.article.summary).replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim()
})
</script>

<template>
  <RouterLink class="care-entry" :to="{ name: 'wiki-article', params: { id: article.id } }">
    <div class="care-entry-line">
      <div class="grow min-w-0">
        <h3>{{ article.title }}</h3>
        <p v-if="summary">{{ summary }}</p>
      </div>
      <img v-if="article.cover_url" :src="article.cover_url" alt="" loading="lazy">
    </div>
    <div class="care-entry-meta">
      <span>{{ article.department_name }}</span>
      <time v-if="article.published_at" :datetime="article.published_at">{{ fmtShortDate(article.published_at) }}</time>
      <span v-if="article.featured_rank > 0" class="care-featured">推荐</span>
    </div>
  </RouterLink>
</template>
