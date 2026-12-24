<script setup lang="ts">
import { computed } from 'vue'
import MarkdownIt from 'markdown-it'
import type { ArticleStaff } from '@/shared'
import { sanitizeHtml } from '@/shared/utils/sanitize-html'

const props = defineProps<{ article: ArticleStaff }>()
const md = new MarkdownIt({ html: true, breaks: true, linkify: true })
const body = computed(() => sanitizeHtml(md.render(props.article.content)))
const published = computed(() => sanitizeHtml(md.render(props.article.published_content)))
</script>

<template>
  <article class="staff-panel staff-record">
    <span class="staff-meta">{{ article.department_name }} · {{ article.author_name }} · 版本 {{ article.version }}</span>
    <h3>{{ article.title }}</h3>
    <div class="staff-summary">
      <dl>
        <dt>适用人群</dt><dd>{{ article.applicable_population || '未填写' }}</dd>
        <dt>资料来源</dt><dd>{{ article.source || '未填写' }}</dd>
        <dt>有效期至</dt><dd>{{ article.valid_until ? new Date(article.valid_until).toLocaleDateString('zh-CN') : '未设置' }}</dd>
        <dt>风险等级</dt><dd :class="{ 'staff-warning': article.content_risk === 'high' }">{{ article.content_risk === 'high' ? '高风险' : '普通' }}</dd>
      </dl>
    </div>
    <p v-if="article.summary" class="staff-meta">摘要 {{ article.summary }}</p>
    <div class="staff-article" v-html="body" />
    <details v-if="article.published_content && article.published_content !== article.content">
      <summary>对照已发布正文</summary>
      <div class="staff-article" v-html="published" />
    </details>
  </article>
</template>
