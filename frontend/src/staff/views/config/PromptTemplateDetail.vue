<script setup lang="ts">
/**
 * Prompt 模板详情 — 新建 / 预览 / 同页编辑（三态复用）
 * 路由：profile/config/prompts/new → 新建（无 id，直接编辑态，以当前生效人格预填）
 * profile/config/prompts/:id → 查看/编辑（有 id，先加载再预览）
 * API: configApi.listPromptTemplates（后端无单条 GET，按 id 客户端过滤）
 * configApi.createPromptTemplate/updatePromptTemplate/deletePromptTemplate
 *
 * 内容边界：模板只承载「可配置人格/口吻」，医疗红线、[资料N] 引用与手机端格式
 * 由后端代码独占并追加（见 configApi.getEffectivePrompt 的 guardrails），此处只提示不可编辑。
 * 行为：is_active=true 时同类型其他版本自动失活；删除生效版本自动回落到系统默认人格。
 * 激活唯一入口：预览态「设为生效版本」按钮（带确认弹窗）；编辑内容不改变生效状态。
 */
import { ref, computed, onMounted } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { FileText, Pencil, Trash2, CheckCircle2, ShieldCheck } from '@lucide/vue'
import { useDsToast, useDsDialog } from '@/shared/composables'
import { AppHeader, DsSwitchRow } from '@/shared/components'
import { configApi, errmsg, fmtDateTime } from '@/shared'
import type { PromptTemplate, PromptTemplateCreateRequest } from '@/shared'

const router = useRouter()
const route = useRoute()
const { showSuccessToast, showFailToast } = useDsToast()
const { showConfirmDialog } = useDsDialog()

const isCreate = computed(() => route.name === 'staff-config-prompt-create')
const templateId = computed(() => Number(route.params.id))

const template = ref<PromptTemplate | null>(null)
const loading = ref(false)
const mode = ref<'preview' | 'edit'>(isCreate.value ? 'edit' : 'preview')
const saving = ref(false)
const justActivated = ref(false)

const typeLabel: Record<string, string> = {
 system: '系统',
}

function typeDisplay(t: { type: string }): string {
 return typeLabel[t.type] ?? t.type
}

// 固定规则（代码独占）：新建时展示，提示管理员这段规则会由系统自动追加。
const guardrails = ref('')

const form = ref<Required<PromptTemplateCreateRequest>>({
 type: 'system',
 content: '',
 is_active: false,
 description: '',
})

async function loadEffective() {
 try {
  const e = await configApi.getEffectivePrompt()
  guardrails.value = e.guardrails
  // 新建态：以当前生效人格为起点（修改口吻即可，不必抄写规则）。
  if (isCreate.value && !form.value.content) form.value.content = e.persona
 } catch (e) {
  showFailToast(errmsg(e, '当前生效提示词读取失败'))
 }
}

async function load() {
 if (isCreate.value) return
 loading.value = true
 try {
 const res = await configApi.listPromptTemplates({ page: 1, page_size: 100 })
 template.value = res.items.find((t) => t.id === templateId.value) ?? null
 } catch (e) {
 showFailToast(errmsg(e, '加载失败'))
 } finally {
 loading.value = false
 }
}

function startEdit() {
 if (!template.value) return
 justActivated.value = false
 form.value = {
 type: template.value.type,
 content: template.value.content,
 is_active: template.value.is_active,
 description: template.value.description,
 }
 mode.value = 'edit'
}

function cancelEdit() {
 if (isCreate.value) {
 router.replace({ name: 'staff-config-prompts' })
 return
 }
 mode.value = 'preview'
}

async function save() {
 if (!form.value.content.trim()) {
 showFailToast('模板内容不能为空')
 return
 }
 saving.value = true
 try {
 if (isCreate.value) {
 const created = await configApi.createPromptTemplate(form.value)
 template.value = created
 mode.value = 'preview'
 showSuccessToast('已创建')
 router.replace({ name: 'staff-config-prompt-detail', params: { id: created.id } })
 } else if (template.value) {
 // 编辑仅更新内容；生效状态由预览态「设为生效版本」单独管理，避免随手保存静默切换激活
 template.value = await configApi.updatePromptTemplate(template.value.id, {
 content: form.value.content,
 })
 mode.value = 'preview'
 showSuccessToast('已保存')
 }
 } catch (e) {
 showFailToast(errmsg(e, '保存失败'))
 } finally {
 saving.value = false
 }
}

async function activate() {
 if (!template.value) return
 try {
 await showConfirmDialog({
 title: '设为生效版本',
 message: `将此 ${typeDisplay(template.value)} 模板（v${template.value.version}）设为生效？同类型其他模板将自动失活。`,
 confirmButtonText: '设为生效',
 cancelButtonText: '取消',
 })
 } catch {
 return
 }
 try {
 template.value = await configApi.updatePromptTemplate(template.value.id, { is_active: true })
 justActivated.value = true
 showSuccessToast('已生效')
 } catch (e) {
 showFailToast(errmsg(e, '激活失败'))
 }
}

async function remove() {
 if (!template.value) return
 if (template.value.is_active) {
 showFailToast('生效版本不可删除，请先激活其他版本')
 return
 }
 try {
 await showConfirmDialog({
 title: '确认删除',
 message: `删除此模板（v${template.value.version}）？`,
 confirmButtonText: '删除',
 danger: true,
 cancelButtonText: '取消',
 })
 } catch {
 return
 }
 try {
 await configApi.deletePromptTemplate(template.value.id)
 showSuccessToast('已删除')
 router.replace({ name: 'staff-config-prompts' })
 } catch (e) {
 showFailToast(errmsg(e, '删除失败'))
 }
}

onMounted(() => {
 loadEffective()
 load()
})
</script>

<template>
  <main class="staff-page">
    <AppHeader :title="isCreate ? '新建模板' : mode === 'edit' ? '编辑模板' : '模板详情'" @back="router.back" />
    <div v-if="loading" class="staff-state" role="status">正在读取模板…</div>
    <div v-else-if="isCreate || template" class="staff-content">
      <section class="staff-feature staff-panel">
        <span class="staff-icon violet"><FileText /></span>
        <div v-if="template && !isCreate">
          <h2>{{ typeDisplay(template) }}模板 · v{{ template.version }}</h2>
          <p>{{ template.description }}</p>
          <span class="ds-tag mt-2" :class="template.is_active ? 'ds-tag--success' : 'ds-tag--default'">{{ template.is_active ? '全院生效中' : '未生效' }}</span>
        </div>
        <div v-else><h2>全院问答模板</h2><p>设置回答的人格与口吻，系统会自动附加固定规则。</p></div>
      </section>
      <template v-if="template && mode === 'preview'">
        <section>
          <div class="staff-line">
            <h2>模板内容</h2>
            <button class="staff-link" @click="startEdit"><Pencil :size="15" />编辑</button>
          </div>
          <div class="staff-panel staff-copy-text p-4">{{ template.content }}</div>
        </section>
        <section>
          <h2>模板信息</h2>
          <dl class="staff-panel staff-info">
            <div><dt>创建时间</dt><dd>{{ fmtDateTime(template.created_at) }}</dd></div>
            <div><dt>最近更新</dt><dd>{{ fmtDateTime(template.updated_at) }}</dd></div>
          </dl>
        </section>
        <p v-if="justActivated" class="staff-summary mt-4" role="status">已设为生效版本，同类型其他版本已自动停用。</p>
        <template v-if="!template.is_active">
          <p class="staff-meta mt-4">此版本暂未用于问答。启用后，同类型其他版本将自动停用。</p>
          <footer class="staff-save">
            <button class="staff-link staff-urgent" @click="remove"><Trash2 :size="16" />删除模板</button>
            <button class="ds-btn ds-btn--primary" @click="activate"><CheckCircle2 :size="17" />设为生效版本</button>
          </footer>
        </template>
      </template>
      <template v-else>
        <section class="staff-form staff-panel">
          <label>
            <span class="staff-field-label">模板内容 <small>{{ form.content.length }} 字</small></span>
            <textarea v-model="form.content" class="ds-textarea" rows="9" placeholder="你是一个健康宣教助手…" />
          </label>
          <label v-if="isCreate">
            <span class="staff-field-label">版本描述</span>
            <input v-model="form.description" class="ds-input" placeholder="模板说明">
          </label>
          <DsSwitchRow v-if="isCreate" v-model="form.is_active" label="创建后立即生效" hint="同类型其他模板将自动停用" />
        </section>
        <section v-if="guardrails" class="staff-panel staff-prompt">
          <h2 class="staff-group-title"><ShieldCheck :size="17" />系统内置规则</h2>
          <p class="staff-meta">以下规则自动附加，无法编辑。</p>
          <div class="staff-copy-text">{{ guardrails }}</div>
        </section>
        <footer class="staff-save">
          <button class="ds-btn ds-btn--secondary" :disabled="saving" @click="cancelEdit">取消</button>
          <button class="ds-btn ds-btn--primary" :disabled="saving" @click="save">{{ saving ? '保存中…' : '保存' }}</button>
        </footer>
      </template>
    </div>
    <div v-else class="staff-state">模板不存在或读取失败<button class="ds-btn ds-btn--secondary" @click="load">重新加载</button></div>
  </main>
</template>
