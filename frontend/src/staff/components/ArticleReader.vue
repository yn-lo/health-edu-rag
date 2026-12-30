<script setup lang="ts">
import type { ArticleStaff } from '@/shared'
import ArticleContent from '@/shared/components/ArticleContent.vue'
import ArticleBody from '@/shared/components/ArticleBody.vue'
import { ARTICLE_STATUS_LABELS } from '@/shared/constants/wiki'

defineProps<{ article: ArticleStaff }>()
</script>

<template>
  <ArticleContent :article="article.content ? article : { ...article, content: article.published_content }" />
  <div class="staff-content">
    <section class="staff-panel staff-reader" aria-label="文章管理信息">
      <div class="staff-line">
        <span>{{ ARTICLE_STATUS_LABELS[article.status] }} · 版本 {{ article.version }}</span>
        <span class="ds-tag" :class="article.content_risk === 'high' ? 'ds-tag--warning' : 'ds-tag--primary'">
          {{ article.content_risk === 'high' ? '高风险' : '普通风险' }}
        </span>
      </div>
      <p v-if="!article.content" class="staff-meta">{{ article.published_content ? '当前展示已发布正文' : '当前仅可查看文章摘要' }}</p>
      <p v-if="article.needs_legacy_review" class="staff-notice mt-4">历史复审 · 旧版未留存已审核的适用人群。复审通过前，患者无法阅读，问答也不会引用此文。</p>
      <p v-if="article.status === 'draft' && article.review_comment" class="staff-notice mt-4">退回意见 · {{ article.review_comment }}</p>
      <dl class="staff-info">
        <div><dt>适用人群</dt><dd>{{ article.applicable_population || '未填写' }}</dd></div>
        <div><dt>资料来源</dt><dd>{{ article.source || '未填写' }}</dd></div>
        <div><dt>有效期至</dt><dd>{{ article.valid_until ? new Date(article.valid_until).toLocaleDateString('zh-CN') : '未设置' }}</dd></div>
        <div><dt>跨科引用</dt><dd>{{ article.allow_reference ? '允许申请，需审批' : '未开放申请' }}</dd></div>
      </dl>
      <details v-if="article.content && article.published_content && article.published_content !== article.content">
        <summary>对照已发布正文</summary>
        <div class="article-reading"><ArticleBody :content="article.published_content" /></div>
      </details>
    </section>
    <slot />
  </div>
</template>
