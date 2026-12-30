<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { BookSearch, Layers, ListFilter, MessagesSquare } from '@lucide/vue'
import { useRouter } from 'vue-router'
import { useDsDialog, useDsToast } from '@/shared/composables'
import { AppHeader } from '@/shared/components'
import { configApi, fmtDateTime, type RAGConfig, type RAGConfigUpdateRequest } from '@/shared'
import { errmsg } from '@/shared/api/client'
import { RAG_LIMITS } from '@/shared/types/config'
import { SUPER_ADMIN_ROLE } from '@/shared/constants/roles'
import { useAuthStore } from '@/stores/auth'

const router = useRouter()
const auth = useAuthStore()
const editable = computed(() => auth.user?.role === SUPER_ADMIN_ROLE)
const { showSuccessToast, showFailToast } = useDsToast()
const { showConfirmDialog } = useDsDialog()
const loading = ref(true)
const saving = ref(false)
const original = ref<RAGConfig>()
const form = ref<RAGConfig>()
const sections = [
  { title: '资料切分', icon: Layers, fields: [
    { key: 'chunk_size', label: '每段字符数', hint: '单段资料的长度上限' },
    { key: 'chunk_overlap', label: '重叠字符数', hint: '相邻段落重复保留的文字长度' },
  ] },
  { title: '检索与排序', icon: ListFilter, fields: [
    { key: 'top_k', label: '候选数量', hint: '向量检索选出的候选段落数' },
    { key: 'max_chunks', label: '最大片段数', hint: '单次检索返回的片段上限' },
    { key: 'similarity_threshold', label: '相似度阈值', hint: '用于过滤匹配度低的片段' },
    { key: 'rerank_threshold', label: '重排阈值', hint: '启用重排时过滤低分结果' },
  ] },
  { title: '回答生成', icon: MessagesSquare, fields: [
    { key: 'generation_token_budget', label: '生成输入预算', hint: '默认 32K（32768 Token）' },
  ] },
] as const

const changes = computed(() => {
  const patch: RAGConfigUpdateRequest = {}
  const errors: string[] = []
  const summary: string[] = []
  const next = form.value
  const prev = original.value
  if (next && prev) {
    for (const { fields } of sections) {
      for (const { key, label } of fields) {
        const { min, max } = RAG_LIMITS[key]
        const value = next[key]
        if (!Number.isFinite(value) || value < min || value > max || (max > 1 && !Number.isInteger(value))) {
          errors.push(label + '超出范围或格式不正确')
        } else if (value !== prev[key]) {
          patch[key] = value
          summary.push(`${label} ${prev[key]} → ${value}`)
        }
      }
    }
    if (next.chunk_overlap >= next.chunk_size) errors.push('重叠字符数必须小于每段字符数')
    if (next.rerank_enabled !== prev.rerank_enabled) {
      patch.rerank_enabled = next.rerank_enabled
      summary.push(next.rerank_enabled ? '启用重排' : '关闭重排')
    }
  }
  return { patch, errors, summary }
})

async function load() {
  loading.value = true
  try {
    original.value = await configApi.getRAGConfig()
    form.value = { ...original.value }
  } catch (e) {
    showFailToast(errmsg(e, '读取检索设置失败'))
  } finally {
    loading.value = false
  }
}

async function save() {
  const { patch, errors, summary } = changes.value
  if (!editable.value || saving.value || errors.length || !summary.length) return
  saving.value = true
  try {
    await showConfirmDialog({
      title: '确认修改全院检索设置',
      message: summary.join('\n'),
      confirmButtonText: '确认保存',
    })
    original.value = await configApi.updateRAGConfig(patch)
    form.value = { ...original.value }
    showSuccessToast('已保存')
  } catch (e) {
    if (e !== 'cancel') showFailToast(errmsg(e, '保存失败'))
  } finally {
    saving.value = false
  }
}
onMounted(load)
</script>

<template>
  <main class="staff-page">
    <AppHeader title="知识检索" @back="router.back" />
    <div v-if="loading" class="staff-state">读取设置中…</div>
    <div v-else-if="!form" class="staff-state" role="alert">
      无法读取全院检索设置
      <button class="ds-btn ds-btn--secondary" @click="load">重新加载</button>
    </div>
    <div v-else class="staff-content">
      <section class="staff-panel staff-feature">
        <span class="staff-icon"><BookSearch /></span>
        <div>
          <h2>{{ editable ? '全院共用' : '全院共用 · 只读' }}</h2>
          <p>{{ editable ? '修改后可能改变各科室问答使用的资料。' : '仅超级管理员可以修改。' }}</p>
          <span class="staff-meta">上次更新 {{ fmtDateTime(form.updated_at) }}</span>
        </div>
      </section>
      <section v-for="section in sections" :key="section.title">
        <h2 class="staff-group-title"><component :is="section.icon" :size="18" />{{ section.title }}</h2>
        <div class="staff-panel staff-numbers">
          <label v-for="field in section.fields" :key="field.key" class="staff-row">
            <span class="grow">
              {{ field.label }}
              <small>{{ field.hint }}</small>
              <small v-if="editable">{{ RAG_LIMITS[field.key].min }} 至 {{ RAG_LIMITS[field.key].max }}</small>
            </span>
            <input
              v-if="editable" v-model.number="form[field.key]" :aria-label="field.label" class="ds-input max-w-24 text-center" type="number"
              :min="RAG_LIMITS[field.key].min" :max="RAG_LIMITS[field.key].max"
              :step="RAG_LIMITS[field.key].max === 1 ? 'any' : 1"
              :inputmode="RAG_LIMITS[field.key].max === 1 ? 'decimal' : 'numeric'" :disabled="saving"
            >
            <span v-else class="shrink-0 whitespace-nowrap">{{ form[field.key] }}</span>
          </label>
          <label v-if="section.title === '检索与排序'" class="staff-row">
            <span class="grow">结果重排</span>
            <span v-if="editable" class="ds-switch">
              <input v-model="form.rerank_enabled" class="ds-switch__input" type="checkbox" :disabled="saving">
              <span class="ds-switch__track"><span class="ds-switch__thumb" /></span>
            </span>
            <span v-else>{{ form.rerank_enabled ? '已开启' : '已关闭' }}</span>
          </label>
        </div>
        <p v-if="section.title === '回答生成'" class="staff-meta">
          提示词、问题、对话历史和参考资料共用预算。优先提供全文，放不下时选取相关章节或片段。请为模型输出预留空间。
        </p>
      </section>
      <template v-if="editable">
        <p v-for="error in changes.errors" :key="error" class="staff-urgent">{{ error }}</p>
        <div class="staff-save">
          <span class="staff-meta" v-if="changes.summary.length">已修改 {{ changes.summary.length }} 项</span>
          <button class="ds-btn ds-btn--primary" :disabled="saving || !!changes.errors.length || !changes.summary.length" @click="save">保存全院设置</button>
        </div>
      </template>
    </div>
  </main>
</template>
