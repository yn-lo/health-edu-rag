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
  <article class="staff-panel staff-reader">
    <div class="staff-line">
      <span class="ds-tag" :class="article.content_risk === 'high' ? 'ds-tag--warning' : 'ds-tag--primary'">
        {{ article.content_risk === 'high' ? '高风险' : '普通风险' }}
      </span>
      <span>版本 {{ article.version }}</span>
    </div>
    <h2>{{ article.title }}</h2>
    <p class="staff-meta">{{ article.department_name }} · {{ article.author_name }}</p>
    <p v-if="article.needs_legacy_review" class="staff-notice mt-4">历史复审 · 旧版未留存已审核的适用人群。复审通过前，患者无法阅读，问答也不会引用此文。</p>
    <p v-if="article.status === 'draft' && article.review_comment" class="staff-notice mt-4">退回意见 · {{ article.review_comment }}</p>
    <dl class="staff-info">
      <div><dt>适用人群</dt><dd>{{ article.applicable_population || '未填写' }}</dd></div>
      <div><dt>资料来源</dt><dd>{{ article.source || '未填写' }}</dd></div>
      <div><dt>有效期至</dt><dd>{{ article.valid_until ? new Date(article.valid_until).toLocaleDateString('zh-CN') : '未设置' }}</dd></div>
    </dl>
    <p v-if="article.summary" class="staff-abstract"><strong>摘要</strong> {{ article.summary }}</p>
    <div v-if="article.content" class="staff-article" v-html="body" />
    <template v-else-if="article.published_content">
      <p class="staff-meta">已发布正文</p>
      <div class="staff-article" v-html="published" />
    </template>
    <p v-else class="staff-meta">当前仅可查看文章摘要</p>
    <details v-if="article.content && article.published_content && article.published_content !== article.content">
      <summary>对照已发布正文</summary>
      <div class="staff-article" v-html="published" />
    </details>
  </article>
</template>
