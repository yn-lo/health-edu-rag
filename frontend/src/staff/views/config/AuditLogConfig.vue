<script setup lang="ts">
/**
 * 配置审计日志 — 只读列表 + 分页 + 实体类型筛选
 * API: configApi.listAuditLogs
 */
import { ref, onMounted } from 'vue'
import { usePageBack } from '@/shared/composables/usePageBack'
import { ROLE_LABEL, type UserRole } from '@/shared/constants/roles'
import { ClipboardList, Plus, Pencil, Trash2 } from '@lucide/vue'
import StaffPager from '@/staff/components/StaffPager.vue'
import { AppHeader } from '@/shared/components'
import { configApi, usePagedList } from '@/shared'
import type { ConfigAuditLog, ConfigAuditEntityType } from '@/shared'

const { goBack } = usePageBack('/staff/profile/config')

// entity_id 筛选：空字符串=不过滤；数字=按 ID 过滤；0=单例配置（RAG/安全话术）审计记录
const filterEntityId = ref('')
const filterType = ref<ConfigAuditEntityType | 'all'>('all')

const { items: logs, loading, failed, page, pageSize, total, load, onFilterChange } = usePagedList<ConfigAuditLog>({
 pageSize: 20,
 fetcher: (params) => {
  const extra: { entity_type?: ConfigAuditEntityType; entity_id?: number } = {}
  if (filterType.value !== 'all') extra.entity_type = filterType.value
  const trimmedId = filterEntityId.value.trim()
  if (trimmedId !== '') {
   const id = Number(trimmedId)
   if (!Number.isNaN(id) && id >= 0) extra.entity_id = id
  }
  return configApi.listAuditLogs({ ...params, ...extra })
 },
})

const typeLabel: Record<ConfigAuditEntityType, string> = {
 ai_provider: '模型服务',
 sensitive_word: '敏感词库',
 safety_rule: '安全规则',
 rag_config: '知识检索',
 safety_message: '安全话术',
 prompt_template: '系统提示词',
 brand_config: '医院品牌',
 home_questions: '首页推荐问题',
}

const actionLabel: Record<string, string> = {
 create: '创建',
 update: '更新',
 delete: '删除',
}

onMounted(load)
</script>

<template>
  <main class="staff-page">
    <AppHeader title="审计日志" @back="goBack" />
    <div class="staff-content">
      <form class="staff-panel staff-audit-filter" @submit.prevent="onFilterChange">
        <div class="staff-search">
          <select v-model="filterType" class="ds-input staff-category" aria-label="配置类型" @change="onFilterChange">
            <option value="all">全部类型</option>
            <option v-for="(name, type) in typeLabel" :key="type" :value="type">{{ name }}</option>
          </select>
          <input v-model="filterEntityId" class="ds-input min-w-0 flex-1" aria-label="实体 ID" inputmode="numeric" pattern="[0-9]*" placeholder="实体 ID">
          <button class="ds-btn ds-btn--primary">筛选</button>
        </div>
        <span class="staff-meta">ID 留空查全部，输入 0 查看单例配置</span>
      </form>
      <div v-if="loading" class="staff-state" role="status">加载中…</div>
      <button v-else-if="failed" class="staff-link" @click="load">日志加载失败，点击重试</button>
      <section v-else-if="logs.length" class="mt-5">
        <h2>变更记录 · {{ total }} 条</h2>
        <div class="staff-timeline">
          <article v-for="log in logs" :key="log.id">
            <span class="staff-icon" :class="{ mint: log.action === 'create', danger: log.action === 'delete' }">
              <component :is="log.action === 'create' ? Plus : log.action === 'delete' ? Trash2 : Pencil" :size="16" />
            </span>
            <div class="staff-panel p-4">
              <div class="flex flex-wrap items-center gap-2">
                <span class="ds-list-item__title">{{ typeLabel[log.entity_type] ?? log.entity_type }} <span v-if="log.entity_id">#{{ log.entity_id }}</span></span>
                <span class="ds-tag" :class="log.action === 'delete' ? 'ds-tag--danger' : log.action === 'create' ? 'ds-tag--success' : 'ds-tag--primary'">{{ actionLabel[log.action] ?? log.action }}</span>
              </div>
              <time class="staff-meta" :datetime="log.created_at">{{ log.created_at.slice(0, 19).replace('T', ' ') }}</time>
              <dl v-if="log.changes && Object.keys(log.changes).length" class="staff-code">
                <div v-for="(value, key) in log.changes" :key="key">
                  <dt>{{ key }}</dt>
                  <dd>{{ JSON.stringify(value) }}</dd>
                </div>
              </dl>
              <span class="staff-meta mt-2">操作者 #{{ log.operator_id }} · {{ ROLE_LABEL[log.operator_role as UserRole] ?? log.operator_role }}</span>
            </div>
          </article>
        </div>
        <StaffPager v-bind="{ page, pageSize, total }" @change="page = $event; load()" />
      </section>
      <div v-else class="staff-state"><ClipboardList class="mx-auto mb-3" :size="28" />暂无审计日志</div>
    </div>
  </main>
</template>
