<script setup lang="ts">
/**
 * AI 提供商编辑/新建表单
 * API: configApi.getAIProvider/createAIProvider/updateAIProvider/deleteAIProvider
 */
import { ref, computed, onMounted } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { Trash2, Link2, SlidersHorizontal, Settings2 } from '@lucide/vue'
import { useDsToast, useDsDialog } from '@/shared/composables'
import { AppHeader, DsPasswordField, DsSwitchRow } from '@/shared/components'
import { configApi, errmsg, RAG_LIMITS } from '@/shared'
import { providerLabels } from './providerLabels'
import type { AIProviderCreateRequest, AIProviderUpdateRequest } from '@/shared'

const router = useRouter()
const route = useRoute()
const { showSuccessToast, showFailToast } = useDsToast()
const { showConfirmDialog } = useDsDialog()

const loading = ref(false)
const saving = ref(false)
const errors = ref<Record<string, string>>({})

const isEditMode = computed(() => !!route.params.id)
const pageTitle = computed(() => (isEditMode.value ? '编辑模型服务' : '新建模型服务'))

const form = ref<AIProviderCreateRequest & { is_active: boolean; is_full_url: boolean }>({
 provider_type: 'llm',
 name: '',
 api_base: '',
 api_key: '',
 model_name: '',
 dimension: undefined,
 priority: 0,
 params: {},
 is_active: true,
 is_full_url: false,
})

// params 编辑：LLM 类型拆为独立表单字段，其他类型保留 JSON 文本域
const paramsText = ref('{}')

/** LLM 常用参数（从 params 对象中读写） */
const llmThinking = ref<'default' | 'on' | 'off'>('default')
const llmTemperature = ref(0.7)
const llmTopP = ref(1)
const llmMaxTokens = ref<number | undefined>(undefined)

const windowFields = [
 { key: 'context_window', label: '总窗口', hint: '模型允许输入与输出合计使用的 Token 数' },
 { key: 'input_token_limit', label: '输入上限', hint: '单次请求可用的最大输入 Token 数' },
 { key: 'output_token_reserve', label: '输出预留', hint: '预留给回复的空间，不会设置服务商的回复上限' },
] as const
type WindowKey = (typeof windowFields)[number]['key']
const windowValues = ref<Partial<Record<WindowKey, number | ''>>>({})
const windowBudget = computed(() => {
 const values = windowValues.value
 if (windowFields.every(({ key }) => numberOrUndefined(values[key]) === undefined)) return {}
 const total = numberOrUndefined(values.context_window)
 const input = numberOrUndefined(values.input_token_limit)
 const reserve = numberOrUndefined(values.output_token_reserve)
 if (!total || !input || !reserve || [total, input, reserve].some(v => !Number.isInteger(v) || v < 1)) {
  return { error: '三个窗口参数须同时填写正整数或全部留空' }
 }
 if (input > total) return { error: '输入上限不能超过总窗口' }
 const available = Math.min(input, total - reserve)
 const minimum = RAG_LIMITS.generation_token_budget.min
 if (available < minimum) return { error: `扣除输出预留后可用输入至少需 ${minimum} Token` }
 if ((numberOrUndefined(llmMaxTokens.value) ?? 0) > reserve) return { error: '单次回复上限不能超过输出预留' }
 return { available }
})

/** 从后端 params 对象同步到 LLM 表单字段 */
function syncParamsToForm(params: Record<string, unknown>) {
 for (const { key } of windowFields) windowValues.value[key] = numberOrUndefined(params[key])
 llmThinking.value = params.enable_thinking === true ? 'on' : params.enable_thinking === false ? 'off' : 'default'
 llmTemperature.value = typeof params.temperature === 'number' ? params.temperature : 0.7
 llmTopP.value = typeof params.top_p === 'number' ? params.top_p : 1
 llmMaxTokens.value = typeof params.max_tokens === 'number' ? params.max_tokens : undefined
}

/** 数字输入清空时 v-model.number 会得到 ''；转成 undefined 避免把空串发给上游模型。 */
function numberOrUndefined(v: unknown): number | undefined {
 return typeof v === 'number' && Number.isFinite(v) ? v : undefined
}

/** 从 LLM 表单字段组装回 params 对象：保留后端已有扩展键，只在用户实际改动时写入受控字段。 */
function buildLlmParams(): Record<string, unknown> {
 const p: Record<string, unknown> = { ...form.value.params }
 if (llmThinking.value === 'default') delete p.enable_thinking
 else p.enable_thinking = llmThinking.value === 'on'
 const orig: Record<string, unknown> = form.value.params ?? {}
 const temperature = numberOrUndefined(llmTemperature.value)
 const topP = numberOrUndefined(llmTopP.value)
 const maxTokens = numberOrUndefined(llmMaxTokens.value)
 const origTemperature = numberOrUndefined(orig.temperature)
 const origTopP = numberOrUndefined(orig.top_p)
 // 原配置没有该键且用户未改动（仍为 UI 默认值）时不新增，避免仅改名称就产生值漂移。
 if (temperature === undefined ||
   (origTemperature === undefined && temperature === 0.7)) {
  delete p.temperature
 } else {
  p.temperature = temperature
 }
 if (topP === undefined || (origTopP === undefined && topP === 1)) {
  delete p.top_p
 } else {
  p.top_p = topP
 }
 if (maxTokens !== undefined && maxTokens > 0) p.max_tokens = maxTokens
 else delete p.max_tokens
 for (const { key } of windowFields) {
  const value = numberOrUndefined(windowValues.value[key])
  if (value === undefined) delete p[key]
  else p[key] = value
 }
 return p
}

async function load() {
 if (!isEditMode.value) return
 loading.value = true
 try {
 const p = await configApi.getAIProvider(Number(route.params.id))
 form.value = {
 provider_type: p.provider_type,
 name: p.name,
 api_base: p.api_base,
 api_key: '',
 model_name: p.model_name,
 dimension: p.dimension ?? undefined,
 priority: p.priority ?? 0,
 params: { ...p.params },
 is_active: p.is_active,
 is_full_url: p.is_full_url,
 }
 paramsText.value = JSON.stringify(p.params ?? {}, null, 2)
 if (p.provider_type === 'llm') syncParamsToForm(p.params ?? {})
 } catch (e) {
 showFailToast(errmsg(e, '加载失败'))
 router.back()
 } finally {
 loading.value = false
 }
}

async function submit() {
 errors.value = {}
 // number 输入清空会得到 ''：提交前归一化，避免后端 *int 解码失败。
 form.value.priority = numberOrUndefined(form.value.priority) ?? 0
 const e: Record<string, string> = {}
 if (!form.value.name.trim()) e.name = '请填写名称'
 if (!form.value.api_base.trim()) e.api_base = '请填写 API Base'
 if (!form.value.model_name.trim()) e.model_name = '请填写模型名'
 if (form.value.provider_type === 'embedding' && !form.value.dimension) e.dimension = '向量模型必须填写维度'
 if (!isEditMode.value && !form.value.api_key) e.api_key = '请填写 API Key'
 // 解析 params：LLM 用独立字段组装，其他类型解析 JSON 文本域
 let parsedParams: Record<string, unknown> = {}
 if (form.value.provider_type === 'llm') {
 if (windowBudget.value.error) e.window = windowBudget.value.error
 parsedParams = buildLlmParams()
 } else {
 const trimmed = paramsText.value.trim()
 if (trimmed) {
 try {
 const parsed = JSON.parse(trimmed)
 if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) {
 e.params = '扩展参数必须是 JSON 对象'
 } else {
 parsedParams = parsed as Record<string, unknown>
 }
 } catch {
 e.params = '扩展参数 JSON 格式错误'
 }
 }
 }
 if (Object.keys(e).length > 0) {
 errors.value = e
 showFailToast('请补全必填项')
 return
 }
 form.value.params = parsedParams

 saving.value = true
 try {
 if (isEditMode.value) {
 const patch: AIProviderUpdateRequest = {
 name: form.value.name,
 api_base: form.value.api_base,
 model_name: form.value.model_name,
 dimension: form.value.dimension,
 priority: form.value.priority,
 params: form.value.params,
 is_active: form.value.is_active,
 is_full_url: form.value.is_full_url,
 }
 if (form.value.api_key) patch.api_key = form.value.api_key
 await configApi.updateAIProvider(Number(route.params.id), patch)
 showSuccessToast('已更新')
 } else {
 await configApi.createAIProvider(form.value)
 showSuccessToast('已创建')
 }
 router.push({ name: 'staff-config-ai-providers' })
 } catch (err) {
 showFailToast(errmsg(err, '保存失败'))
 } finally {
 saving.value = false
 }
}

async function remove() {
 try {
 await showConfirmDialog({
 title: '确认删除',
 message: `删除「${form.value.name}」？此操作不可恢复。`,
 confirmButtonText: '删除',
 danger: true,
 cancelButtonText: '取消',
 })
 } catch {
 return
 }
 try {
 await configApi.deleteAIProvider(Number(route.params.id))
 showSuccessToast('已删除')
 router.push({ name: 'staff-config-ai-providers' })
 } catch (e) {
 showFailToast(errmsg(e, '删除失败'))
 }
}

onMounted(() => {
 load()
})
</script>

<template>
  <main class="staff-page">
    <AppHeader :title="pageTitle" @back="router.back" />
    <div v-if="loading" class="staff-state" role="status">正在读取服务…</div>
    <div v-else class="staff-content">
      <div class="staff-options staff-segment">
        <button v-for="(label, type) in providerLabels" :key="type" :disabled="isEditMode"
          :aria-pressed="form.provider_type === type" @click="form.provider_type = type">{{ label }}</button>
      </div>
      <section>
        <h2 class="staff-group-title"><Link2 :size="19" />连接信息</h2>
        <div class="staff-form staff-panel">
          <label>
            <span class="staff-field-label">服务名称 <small>必填</small></span>
            <input v-model="form.name" class="ds-input" :class="{ 'ds-input--error': errors.name }" placeholder="如 院内问答模型">
            <span v-if="errors.name" class="ds-field-error">{{ errors.name }}</span>
          </label>
          <div>
            <label for="api-base" class="staff-field-label">服务地址 <small>API Base · 必填</small></label>
            <input id="api-base" v-model="form.api_base" class="ds-input" inputmode="url" :class="{ 'ds-input--error': errors.api_base }" placeholder="https://api.openai.com/v1">
            <p v-if="errors.api_base" class="ds-field-error">{{ errors.api_base }}</p>
            <DsSwitchRow v-model="form.is_full_url" class="mt-4" label="使用完整链接" hint="地址需包含版本路径，系统不再拼接 /v1" />
          </div>
          <div>
            <span class="staff-field-label">访问密钥 <small>API Key · {{ isEditMode ? '留空不改' : '必填' }}</small></span>
            <DsPasswordField v-model="form.api_key" aria-label="API Key" autocomplete="new-password" :error="!!errors.api_key" :placeholder="isEditMode ? '留空保留原有密钥' : '请输入 API Key'" />
            <p v-if="errors.api_key" class="ds-field-error">{{ errors.api_key }}</p>
          </div>
          <label>
            <span class="staff-field-label">模型名 <small>必填</small></span>
            <input v-model="form.model_name" class="ds-input" :class="{ 'ds-input--error': errors.model_name }" placeholder="如 gpt-4">
            <span v-if="errors.model_name" class="ds-field-error">{{ errors.model_name }}</span>
          </label>
          <label v-if="form.provider_type === 'embedding'">
            <span class="staff-field-label">向量维度 <small>必填</small></span>
            <input v-model.number="form.dimension" type="number" min="1" class="ds-input" :class="{ 'ds-input--error': errors.dimension }" placeholder="如 1024">
            <span v-if="errors.dimension" class="ds-field-error">{{ errors.dimension }}</span>
            <small v-else class="staff-meta">修改维度前需清空已有向量化切片。</small>
          </label>
        </div>
      </section>
      <section>
        <h2 class="staff-group-title"><Settings2 :size="18" />启用与优先级</h2>
        <div class="staff-panel staff-numbers">
          <DsSwitchRow v-model="form.is_active" class="staff-row" label="启用服务" hint="关闭后不参与问答和检索" />
          <label class="staff-row">
            <span class="grow">优先级<small>0 为主用，1 起依次备用。回答开始输出后不再切换。</small>
              <small v-if="form.provider_type === 'embedding'">备用服务必须与主用服务同模型、同维度。</small>
            </span>
            <input v-model.number="form.priority" type="number" min="0" max="1000" class="ds-input max-w-24 text-center" placeholder="0">
          </label>
        </div>
      </section>
      <section>
        <h2 class="staff-group-title"><SlidersHorizontal :size="18" />高级配置</h2>
        <div v-if="form.provider_type === 'llm'" class="staff-panel staff-numbers">
          <label class="staff-row">
            <span class="grow">思考模式<small>用于理解、回答和审核。仅在模型支持时指定，轮询池内各服务分别设置。</small></span>
            <select v-model="llmThinking" aria-label="思考模式" class="ds-input max-w-32">
              <option value="default">服务商默认</option>
              <option value="on">开启</option>
              <option value="off">关闭</option>
            </select>
          </label>
          <label class="staff-row">
            <span class="grow">Temperature<small>0 至 2，越高越随机</small></span>
            <input v-model.number="llmTemperature" type="number" min="0" max="2" step="0.1" class="ds-input max-w-24 text-center" placeholder="0.7">
          </label>
          <label class="staff-row">
            <span class="grow">Top P<small>0 至 1，核采样概率</small></span>
            <input v-model.number="llmTopP" type="number" min="0" max="1" step="0.1" class="ds-input max-w-24 text-center" placeholder="1">
          </label>
          <label class="staff-row">
            <span class="grow">Max Tokens<small>单次回复上限，留空使用服务商默认值</small></span>
            <input v-model.number="llmMaxTokens" type="number" min="1" step="1" aria-label="单次回复上限" class="ds-input max-w-28 text-center" placeholder="默认">
          </label>
        </div>
        <template v-if="form.provider_type === 'llm'">
          <h2 class="staff-group-title">上下文窗口</h2>
          <div class="staff-panel staff-numbers">
            <label v-for="field in windowFields" :key="field.key" class="staff-row">
              <span class="grow">{{ field.label }}<small>{{ field.hint }}</small></span>
              <input v-model.number="windowValues[field.key]" :aria-label="field.label" type="number" min="1" step="1"
                class="ds-input max-w-28 text-center" placeholder="未设置">
            </label>
            <div class="staff-row" aria-live="polite">
              <span v-if="windowBudget.error" class="ds-field-error">{{ windowBudget.error }}</span>
              <span v-else-if="windowBudget.available" class="grow">
                可用输入 {{ windowBudget.available.toLocaleString('zh-CN') }} Token
                <small>生成时还受知识检索预算和模型池中较小窗口的限制。提示词和资料都占用输入空间。</small>
              </span>
              <span v-else class="grow"><small>按服务商公布的规格填写三项。全部留空时沿用现有预算，不额外限制模型窗口。</small></span>
            </div>
          </div>
        </template>
        <div v-else class="staff-form staff-panel">
          <label>
            <span class="staff-field-label">扩展参数 <small>JSON · 可选</small></span>
            <textarea v-model="paramsText" rows="5" class="ds-textarea ds-textarea--mono" :class="{ 'ds-textarea--error': errors.params }" />
            <span v-if="errors.params" class="ds-field-error">{{ errors.params }}</span>
          </label>
        </div>
      </section>
      <footer class="staff-save">
        <button v-if="isEditMode" class="staff-link staff-urgent" :disabled="saving" @click="remove"><Trash2 :size="17" />删除</button>
        <button class="ds-btn ds-btn--primary" :disabled="saving" @click="submit">{{ saving ? '保存中…' : '保存' }}</button>
      </footer>
    </div>
  </main>
</template>
