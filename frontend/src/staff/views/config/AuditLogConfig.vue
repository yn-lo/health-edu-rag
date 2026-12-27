<script setup lang="ts">
/**
 * 配置审计日志 — 只读列表 + 分页 + 实体类型筛选
 * API: configApi.listAuditLogs
 */
import { ref, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { ROLE_LABEL, type UserRole } from '@/shared/constants/roles'
import { ClipboardList } from '@lucide/vue'
import StaffPager from '@/staff/components/StaffPager.vue'
import { AppHeader } from '@/shared/components'
import { configApi, usePagedList } from '@/shared'
import type { ConfigAuditLog, ConfigAuditEntityType } from '@/shared'

const router = useRouter()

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
}

const actionLabel: Record<string, string> = {
 create: '创建',
 update: '更新',
 delete: '删除',
}

function fmtChanges(changes: Record<string, unknown> | null): string {
 if (!changes) return ''
 return Object.entries(changes)
 .map(([k, v]) => `${k}: ${JSON.stringify(v)}`)
 .join(', ')
}

onMounted(load)
</script>

<template>
 <main class="staff-page">
 <AppHeader title="审计日志" @back="router.back" />

 <div class="staff-content">
  <select v-model="filterType" class="ds-input" aria-label="配置类型" @change="onFilterChange">
   <option value="all">全部类型</option>
   <option v-for="(name, type) in typeLabel" :key="type" :value="type">{{ name }}</option>
  </select>
  <form class="mt-3 flex items-center gap-2" @submit.prevent="onFilterChange">
   <input v-model="filterEntityId" class="ds-input flex-1" aria-label="实体 ID" inputmode="numeric" pattern="[0-9]*" placeholder="实体 ID，留空查全部">
   <button class="ds-btn ds-btn--primary">筛选</button>
  </form>
  <p class="staff-meta">输入 0 可查看单例配置的变更</p>
  <div v-if="loading" class="staff-state" role="status">加载中…</div>
  <button v-else-if="failed" class="staff-link" @click="load">日志加载失败，点击重试</button>
  <template v-else-if="logs.length">
   <h2 class="mt-4">变更记录 · {{ total }} 条</h2>
   <div class="ds-list">
    <article v-for="log in logs" :key="log.id" class="ds-list-item ds-list-item--divider">
     <div class="ds-list-item__content">
      <div class="flex flex-wrap items-center gap-2">
       <span class="ds-tag" :class="log.action === 'delete' ? 'ds-tag--danger' : log.action === 'create' ? 'ds-tag--success' : 'ds-tag--primary'">
        {{ actionLabel[log.action] ?? log.action }}
       </span>
       <span class="ds-list-item__title">{{ typeLabel[log.entity_type] ?? log.entity_type }} <span v-if="log.entity_id">#{{ log.entity_id }}</span></span>
      </div>
      <div class="ds-list-item__meta justify-between">
       <span>操作者 #{{ log.operator_id }} · {{ ROLE_LABEL[log.operator_role as UserRole] ?? log.operator_role }}</span>
       <time :datetime="log.created_at">{{ log.created_at.slice(0, 19).replace('T', ' ') }}</time>
      </div>
      <code v-if="log.changes && Object.keys(log.changes).length" class="staff-code">{{ fmtChanges(log.changes) }}</code>
     </div>
    </article>
   </div>
   <StaffPager v-bind="{ page, pageSize, total }" @change="page = $event; load()" />
  </template>
  <div v-else class="staff-state">
   <ClipboardList class="mx-auto mb-3" :size="28" />
   暂无审计日志
  </div>
 </div>
 </main>
</template>
