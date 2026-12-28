<script setup lang="ts">
import StaffPager from '@/staff/components/StaffPager.vue'
/**
 * 系统提示词 — 顶部展示当前生效提示词（不可删除），下方列出历史版本
 * API: configApi.getEffectivePrompt / listPromptTemplates / updatePromptTemplate
 */
import { ref, computed, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { ChevronRight, ShieldCheck, FileText, Trash2 } from '@lucide/vue'
import { useDsToast, useDsDialog } from '@/shared/composables'
import { AppHeader } from '@/shared/components'
import DsSearchBox from '@/shared/components/DsSearchBox.vue'
import { configApi, errmsg, usePagedList, fmtDateTime } from '@/shared'
import type { PromptTemplate, EffectivePromptResponse } from '@/shared'

const router = useRouter()
const { showSuccessToast, showFailToast } = useDsToast()
const { showConfirmDialog } = useDsDialog()

// ---- 当前生效提示词 ----
const effectivePrompt = ref<EffectivePromptResponse | null>(null)

const effectiveFailed = ref(false)
async function loadEffective() {
 effectiveFailed.value = false
 effectivePrompt.value = null
 try {
 effectivePrompt.value = await configApi.getEffectivePrompt()
 } catch (e) {
 effectiveFailed.value = true
 showFailToast(errmsg(e, "读取生效提示词失败"))
 }
}

// ---- 历史版本列表 ----
const search = ref('')
const filterActive = ref<'all' | 'active' | 'inactive'>('all')

const { items: templates, loading, failed, page, pageSize, total, load, onFilterChange } = usePagedList<PromptTemplate>({
 pageSize: 50,
 search,
 match: (t, q) => t.content.toLowerCase().includes(q) || t.description.toLowerCase().includes(q),
 fetcher: (params) => configApi.listPromptTemplates({
  ...params,
  ...(filterActive.value === 'active' ? { is_active: true } : {}),
  ...(filterActive.value === 'inactive' ? { is_active: false } : {}),
 }),
})

const activeCount = computed(() => templates.value.filter(t => t.is_active).length)
const inactiveCount = computed(() => templates.value.filter(t => !t.is_active).length)


function goDetail(t: PromptTemplate) {
 router.push({ name: 'staff-config-prompt-detail', params: { id: t.id } })
}

async function activate(t: PromptTemplate) {
 try {
 await showConfirmDialog({
 title: '设为生效版本',
 message: `将 v${t.version} 设为生效？当前生效版本将自动失活。`,
 confirmButtonText: '设为生效',
 cancelButtonText: '取消',
 })
 } catch {
 return
 }
 try {
 await configApi.updatePromptTemplate(t.id, { is_active: true })
 showSuccessToast('已生效')
 await Promise.all([loadEffective(), load()])
 } catch (e) {
 showFailToast(errmsg(e, '激活失败'))
 }
}

async function del(t: PromptTemplate) {
 const warn = t.is_active
 ? '此版本当前正在生效。删除后自动回落到系统默认人格，固定规则不受影响。'
 : '删除后不可恢复。'
 try {
 await showConfirmDialog({
 title: '删除提示词版本',
 message: `确认删除 v${t.version}？${warn}`,
 confirmButtonText: '删除',
 cancelButtonText: '取消',
 })
 } catch {
 return
 }
 try {
 await configApi.deletePromptTemplate(t.id)
 showSuccessToast('已删除')
 await Promise.all([loadEffective(), load()])
 } catch (e) {
 showFailToast(errmsg(e, '删除失败'))
 }
}

onMounted(() => {
 Promise.all([loadEffective(), load()])
})
</script>

<template>
  <main class="staff-page">
    <AppHeader title="系统提示词" show-create @create="router.push({ name: 'staff-config-prompt-create' })" @back="router.back" />
    <div class="staff-content">
      <section v-if="effectivePrompt" class="staff-panel staff-prompt">
        <div class="staff-line">
          <h2 class="staff-group-title"><ShieldCheck :size="19" />当前生效</h2>
          <span class="ds-tag ds-tag--success">{{ effectivePrompt.source === 'default' ? '系统默认' : '自定义 v' + effectivePrompt.version }}</span>
        </div>
        <p class="staff-meta">可配置的人格与口吻</p>
        <div class="staff-copy-text">{{ effectivePrompt.persona }}</div>
        <details>
          <summary>查看系统内置规则</summary>
          <p class="staff-meta">随提示词自动附加，无法编辑。</p>
          <div class="staff-copy-text">{{ effectivePrompt.guardrails }}</div>
        </details>
      </section>
      <button v-else-if="effectiveFailed" class="staff-link" @click="loadEffective">读取失败，点击重试</button>
      <div v-else class="staff-state" role="status">正在读取生效版本…</div>
      <section>
        <div class="staff-line mb-3">
          <h2>版本历史</h2>
          <span v-if="!loading && !failed">本页 {{ templates.length }} · 生效 {{ activeCount }} · 未生效 {{ inactiveCount }}</span>
        </div>
        <div class="staff-search">
          <DsSearchBox v-model="search" placeholder="搜索内容或描述" />
          <select v-model="filterActive" aria-label="版本状态" class="ds-input staff-category" @change="onFilterChange">
            <option value="all">全部状态</option>
            <option value="active">生效</option>
            <option value="inactive">未生效</option>
          </select>
        </div>
        <div v-if="loading" class="staff-state" role="status">加载中…</div>
        <button v-else-if="failed" class="staff-link" @click="load">读取版本失败，点击重试</button>
        <div v-else-if="!templates.length" class="staff-state">{{ search.trim() ? '没有匹配版本' : '暂无历史版本' }}</div>
        <article v-for="t in templates" v-else :key="t.id" class="staff-panel staff-record">
          <button class="w-full text-left" @click="goDetail(t)">
            <span class="staff-line">
              <span class="ds-list-item__title flex items-center gap-2">
                <FileText class="text-icon-brand" :size="17" />v{{ t.version }}
                <span v-if="t.is_active" class="ds-tag ds-tag--success">生效</span>
              </span>
              <ChevronRight :size="18" />
            </span>
            <span class="staff-copy-text line-clamp-2">{{ t.content }}</span>
          </button>
          <div class="staff-line staff-version-actions">
            <time>{{ fmtDateTime(t.updated_at) }}</time>
            <button v-if="!t.is_active" class="staff-link ml-auto" @click="activate(t)">设为生效</button>
            <button class="staff-link staff-urgent" :aria-label="'删除 v' + t.version" @click="del(t)"><Trash2 :size="17" /></button>
          </div>
        </article>
      </section>
      <StaffPager v-if="!loading && !failed" v-bind="{ page, pageSize, total }" @change="page = $event; load()" />
    </div>
  </main>
</template>
