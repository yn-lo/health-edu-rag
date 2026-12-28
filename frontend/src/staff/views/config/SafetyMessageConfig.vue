<script setup lang="ts">
/**
 * 安全话术配置 — 6 字段单例 GET/PUT
 * API: configApi.getSafetyMessages/updateSafetyMessages
 * 当前阶段实际消费：通过适配器注入聊天流，Redis 缓存
 */
import { ref, reactive, onMounted } from 'vue'
import { MessagesSquare } from '@lucide/vue'
import { useDsToast } from '@/shared/composables'
import SettingsPage from '@/staff/components/SettingsPage.vue'
import { configApi } from '@/shared'
import { errmsg } from '@/shared/api/client'

const { showSuccessToast, showFailToast } = useDsToast()

const loading = ref(true)
const loaded = ref(false)
const saving = ref(false)
const updated_at = ref('')

const form = reactive({
 rejection_message: '',
 emergency_message: '',
 safety_warning_message: '',
 crisis_response: '',
 no_knowledge_message: '',
 system_error_message: '',
})

// 输入侧：患者消息命中敏感词时触发推送
const inputSideFields: { key: keyof typeof form; label: string; description: string; placeholder: string; rows: number; required: boolean }[] = [
 { key: 'emergency_message', label: '紧急响应话术', description: '一般急症立即推送就医提醒。疑似无反应或呼吸停止时优先发送固定的现场急救指引。', placeholder: '您描述的症状需要紧急就医，请立即前往最近的医院急诊科或拨打 120。', rows: 3, required: true },
 { key: 'crisis_response', label: '危机干预话术', description: '患者消息命中自杀/自残相关关键词时，推送心理危机干预文本（建议包含心理援助热线）。', placeholder: '如果您正在经历心理困扰或有自伤想法，请立即拨打心理援助热线 400-161-9995，或前往最近的医院急诊科。', rows: 3, required: false },
 { key: 'rejection_message', label: '输入拒答话术', description: '注入攻击命中或 LLM 审查判定输入不当时，以此话术拒答，不调用 AI 生成回答。', placeholder: '抱歉，我无法回答这个问题，建议您咨询您的主治医生。', rows: 3, required: true },
]

// 输出侧：AI 回答检测 / 知识库检索 / 系统异常时触发推送
const outputSideFields: { key: keyof typeof form; label: string; description: string; placeholder: string; rows: number; required: boolean }[] = [
 { key: 'no_knowledge_message', label: '无知识话术', description: '知识库检索成功但无相关结果时，以此话术告知患者。', placeholder: '抱歉，知识库中暂无与您问题相关的内容，建议您咨询主治医生或换个问法试试。', rows: 3, required: true },
 { key: 'system_error_message', label: '系统异常话术', description: '知识库检索服务故障或模型返回空回答时，以此话术告知患者。', placeholder: '抱歉，系统暂时繁忙未能生成回答，请稍后重试。', rows: 3, required: true },
 { key: 'safety_warning_message', label: '安全警告话术', description: 'AI 回答涉及用药或治疗建议时，在回答末尾追加安全警告（含用药免责声明）。', placeholder: '请注意：以上信息仅供参考，不能替代专业医疗诊断和治疗。用药请严格遵照医嘱，如有疑问请咨询您的主治医生或药师。', rows: 2, required: false },
]

/** 输入/输出侧话术分组渲染（合并结构相同的两块，消除模板重复） */
const activeSection = ref(0)
const messageSideSections = [
 { title: '患者消息触发', fields: inputSideFields },
 { title: '回答与服务异常', fields: outputSideFields },
]

async function load() {
 loaded.value = false
 loading.value = true
 try {
 const m = await configApi.getSafetyMessages()
 form.rejection_message = m.rejection_message
 form.emergency_message = m.emergency_message
 form.safety_warning_message = m.safety_warning_message
 form.crisis_response = m.crisis_response
 form.no_knowledge_message = m.no_knowledge_message
 form.system_error_message = m.system_error_message
 updated_at.value = m.updated_at
 loaded.value = true
 } catch (e) {
 showFailToast(errmsg(e, '加载失败'))
 } finally {
 loading.value = false
 }
}

async function save() {
 const invalid = messageSideSections.findIndex(section =>
  section.fields.some(field => field.required && !form[field.key].trim()),
 )
 if (invalid !== -1) {
  activeSection.value = invalid
  showFailToast('请填写带星号的必填话术')
  return
 }
 saving.value = true
 try {
 const m = await configApi.updateSafetyMessages({ ...form })
 updated_at.value = m.updated_at
 showSuccessToast('已保存')
 } catch (e) {
 showFailToast(errmsg(e, '保存失败'))
 } finally {
 saving.value = false
 }
}

onMounted(load)
</script>

<template>
  <SettingsPage title="安全话术" :loading="loading" :loaded="loaded" :updated-at="updated_at" :saving="saving" @retry="load" @save="save">
    <section class="staff-panel staff-feature">
      <span class="staff-icon mint"><MessagesSquare /></span>
      <div>
        <h2>患者端自动回复</h2>
        <p>触发对应场景时自动发送，读取失败时使用内置话术。</p>
      </div>
    </section>
    <div class="staff-options staff-segment">
      <button v-for="(section, index) in messageSideSections" :key="section.title" :aria-pressed="activeSection === index" @click="activeSection = index">{{ section.title }}</button>
    </div>
    <section v-for="(section, index) in messageSideSections" v-show="activeSection === index" :key="section.title" class="staff-messages">
      <div class="staff-panel staff-form">
        <label v-for="field in section.fields" :key="field.key">
          <span class="staff-field-label">
            <span>{{ field.label }}<span v-if="field.required" class="staff-urgent"> *</span></span>
            <small>{{ form[field.key].length }} 字</small>
          </span>
          <span class="staff-meta mb-2">{{ field.description }}</span>
          <textarea v-model="form[field.key]" :aria-label="field.label" :rows="field.rows" :placeholder="field.placeholder" class="ds-textarea" />
        </label>
      </div>
    </section>
  </SettingsPage>
</template>
