<script setup lang="ts">
/**
 * 安全策略总览 — 展示后端实际生效的敏感词、输出规则、话术及来源
 * API: configApi.getSafetyPolicy
 */
import { ref, computed, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { ShieldCheck, Database, Code2, ChevronRight } from '@lucide/vue'
import { useDsToast } from '@/shared/composables'
import { AppHeader } from '@/shared/components'
import { configApi } from '@/shared'
import { errmsg } from '@/shared/api/client'
import type {
 SafetyPolicyResponse,
 SafetyPolicyWords,
 SafetyPolicyOutputRule,
 SafetyMessages,
 SensitiveWordCategory,
 SafetyRuleCategory,
} from '@/shared'

const router = useRouter()
const { showFailToast } = useDsToast()

const loading = ref(false)
const activeSection = ref(0)
const policy = ref<SafetyPolicyResponse | null>(null)

const categoryLabel: Record<SensitiveWordCategory, string> = {
 suicide: '自杀/自残',
 emergency: '急诊/紧急',
 injection: '注入攻击',
}

const ruleCategoryLabel: Record<SafetyRuleCategory, string> = {
 stop_medication: '停药建议',
 prescription: '处方建议',
 diagnosis: '诊断建议',
 delay_medical: '延误就医',
 other: '其他',
}

const ruleActionLabel: Record<string, string> = {
 block: '拦截',
 replace: '替换',
}

const sourceLabel: Record<string, string> = {
 default: '默认值',
 database: '医院配置',
 hardcoded: '系统内置',
}

const sourceIcon: Record<string, typeof Database> = {
 default: Code2,
 database: Database,
 hardcoded: Code2,
}

/** 安全话术字段（key/label）— heroStats 与话术列表共用，避免写死数量 */
type MessageFieldKey = Exclude<keyof SafetyMessages, 'updated_at'>
const messageLabels: Record<MessageFieldKey, string> = {
 rejection_message: '拒答话术',
 emergency_message: '紧急响应话术',
 crisis_response: '危机干预话术',
 safety_warning_message: '安全警告话术',
 no_knowledge_message: '无知识话术',
 system_error_message: '系统异常话术',
}
const messageKeys = Object.keys(messageLabels) as MessageFieldKey[]

const heroStats = computed(() => {
 if (!policy.value) return []
 const p = policy.value
 const wordCount = p.input_sensitive_words.suicide.words.length
 + p.input_sensitive_words.emergency.words.length
 + p.input_sensitive_words.injection.words.length
 return [
 { value: wordCount, label: '敏感词' },
 { value: p.output_rules.length, label: '输出规则' },
 { value: messageKeys.length, label: '安全话术' },
 ]
})

const wordSections = computed<{ category: string; label: string; data: SafetyPolicyWords }[]>(() => {
 if (!policy.value) return []
 const p = policy.value
 return [
 { category: 'suicide', label: categoryLabel.suicide, data: p.input_sensitive_words.suicide },
 { category: 'emergency', label: categoryLabel.emergency, data: p.input_sensitive_words.emergency },
 { category: 'injection', label: categoryLabel.injection, data: p.input_sensitive_words.injection },
 ]
})

const groupedRules = computed<{ category: SafetyRuleCategory; label: string; rules: SafetyPolicyOutputRule[] }[]>(() => {
 if (!policy.value) return []
 const groups: Record<string, SafetyPolicyOutputRule[]> = {}
 for (const r of policy.value.output_rules) {
 const list = groups[r.category] ?? []
 list.push(r)
 groups[r.category] = list
 }
 const order: SafetyRuleCategory[] = ['stop_medication', 'prescription', 'diagnosis', 'delay_medical', 'other']
 const result: { category: SafetyRuleCategory; label: string; rules: SafetyPolicyOutputRule[] }[] = []
 for (const c of order) {
 const rules = groups[c]
 if (rules && rules.length > 0) result.push({ category: c, label: ruleCategoryLabel[c], rules })
 }
 return result
})

const messageFields = computed(() => {
 if (!policy.value) return []
 const m = policy.value.messages
 return messageKeys.map(key => ({ key, label: messageLabels[key], value: m[key] }))
})

async function load() {
 loading.value = true
 try {
 policy.value = await configApi.getSafetyPolicy()
 } catch (e) {
 showFailToast(errmsg(e, '加载失败'))
 } finally {
 loading.value = false
 }
}

function goEdit(routeName: string) {
 router.push({ name: routeName })
}

onMounted(load)
</script>

<template>
  <main class="staff-page">
    <AppHeader title="安全策略总览" @back="router.back" />
    <div v-if="loading" class="staff-state" role="status">加载中…</div>
    <div v-else-if="policy" class="staff-content">
      <div class="staff-panel staff-policy">
        <div class="staff-feature">
          <span class="staff-icon mint"><ShieldCheck /></span>
          <div><h2>全院生效策略</h2><p>查看实际使用的内容和配置来源</p></div>
        </div>
        <div class="staff-stats">
          <button v-for="(stat,index) in heroStats" :key="stat.label" :aria-pressed="activeSection === index" @click="activeSection = index">
            <b>{{ stat.value }}</b>{{ stat.label }}
          </button>
        </div>
      </div>
      <section v-if="activeSection === 0">
        <div class="staff-line">
          <h2>输入敏感词</h2>
          <button class="staff-link" @click="goEdit('staff-config-sensitive-words')">管理词库<ChevronRight :size="16" /></button>
        </div>
        <div class="staff-panel staff-form">
          <div v-for="sec in wordSections" :key="sec.category">
            <div class="staff-field-label">
              {{ sec.label }}
              <small class="flex items-center gap-1"><component :is="sourceIcon[sec.data.source]" :size="13" />{{ sourceLabel[sec.data.source] }}</small>
            </div>
            <div class="staff-words"><span v-for="word in sec.data.words" :key="word">{{ word }}</span></div>
            <p v-if="!sec.data.words.length" class="staff-meta">暂无敏感词</p>
          </div>
        </div>
      </section>
      <section v-else-if="activeSection === 1">
        <div class="staff-line">
          <h2>输出安全规则</h2>
          <button class="staff-link" @click="goEdit('staff-config-safety-rules')">管理规则<ChevronRight :size="16" /></button>
        </div>
        <div v-if="!groupedRules.length" class="staff-state">暂无生效规则</div>
        <div v-for="group in groupedRules" :key="group.category" class="staff-panel staff-record">
          <strong>{{ group.label }}</strong>
          <div v-for="(rule, idx) in group.rules" :key="idx" class="mt-3">
            <div class="staff-line">
              <span class="ds-tag" :class="rule.action === 'block' ? 'ds-tag--warning' : 'ds-tag--primary'">{{ ruleActionLabel[rule.action] || rule.action }}</span>
              <span>{{ sourceLabel[rule.source] }}</span>
            </div>
            <code class="staff-code">{{ rule.pattern }}</code>
            <p v-if="rule.replacement" class="staff-meta">替换为 {{ rule.replacement }}</p>
          </div>
        </div>
      </section>
      <section v-else>
        <div class="staff-line">
          <h2>安全话术</h2>
          <button class="staff-link" @click="goEdit('staff-config-safety-messages')">编辑话术<ChevronRight :size="16" /></button>
        </div>
        <div class="staff-panel staff-form">
          <div v-for="field in messageFields" :key="field.key">
            <strong>{{ field.label }}</strong>
            <p class="staff-meta whitespace-pre-line">{{ field.value || '未设置' }}</p>
          </div>
        </div>
      </section>
    </div>
    <div v-else class="staff-state" role="alert">
      无法读取生效策略
      <button class="ds-btn ds-btn--secondary" @click="load">重新加载</button>
    </div>
  </main>
</template>
