<script setup lang="ts">
/**
 * AI 提供商配置 — 列表
 * 展示方式：按能力（LLM / Embedding / Rerank）分组，组内按 priority 呈现主备链。
 * API: configApi.listAIProviders/updateAIProvider/deleteAIProvider
 */
import { ref, computed, onMounted } from 'vue'
import type { Component } from 'vue'
import { useRouter } from 'vue-router'
import { Brain, Layers, ArrowUpDown, Plug, CheckCheck, Pencil } from '@lucide/vue'
import { useDsDialog, useDsToast } from '@/shared/composables'
import { AppHeader, StatRow } from '@/shared/components'
import DsSearchBox from '@/shared/components/DsSearchBox.vue'
import { configApi } from '@/shared'
import { errmsg } from '@/shared/api/client'
import type { AIProvider, AIProviderType } from '@/shared'
import { providerLabels } from './providerLabels'

const router = useRouter()
const { showSuccessToast, showFailToast } = useDsToast()

const providers = ref<AIProvider[]>([])
const loading = ref(true)
const failed = ref(false)
const { showConfirmDialog } = useDsDialog()
const switching = ref(false)
const search = ref('')

const PROVIDER_TYPES = Object.keys(providerLabels) as AIProviderType[]

const typeIcon: Record<AIProviderType, Component> = {
  llm: Brain,
  embedding: Layers,
  rerank: ArrowUpDown,
}

type ChainRole = 'main' | 'backup' | 'inactive'

interface ChainItem {
  provider: AIProvider
  role: ChainRole
  backupOrder: number
}

interface ProviderSection {
  type: AIProviderType
  label: string
  icon: Component
  activeCount: number
  items: ChainItem[]
}

const heroStats = computed(() =>
  PROVIDER_TYPES.map((type) => ({
    value: providers.value.filter((p) => p.provider_type === type && p.is_active).length,
    label: providerLabels[type],
  })),
)

/** 按能力分组：组内先按 priority 排列主备链，再列出未启用项。 */
const sections = computed<ProviderSection[]>(() => {
  const q = search.value.trim().toLowerCase()
  return PROVIDER_TYPES.map((type) => {
    const list = providers.value.filter((p) => p.provider_type === type)
    const active = list.filter((p) => p.is_active)
    const items: ChainItem[] = active.map((provider, i) => ({
      provider,
      role: i === 0 ? 'main' : 'backup',
      backupOrder: i,
    }))
    for (const provider of list.filter((p) => !p.is_active)) {
      items.push({ provider, role: 'inactive', backupOrder: 0 })
    }
    const matches = items.filter(({ provider }) =>
      provider.name.toLowerCase().includes(q) || provider.model_name.toLowerCase().includes(q),
    )
    return { type, label: providerLabels[type], icon: typeIcon[type], activeCount: active.length, items: matches }
  }).filter((section) => section.items.length > 0)
})

function roleLabel(item: ChainItem): string {
  if (item.role === 'main') return '主用'
  if (item.role === 'backup') return `备用 ${item.backupOrder}`
  return '未启用'
}

function roleClass(item: ChainItem): string {
  return item.role === 'main' ? 'ds-tag ds-tag--primary' : 'ds-tag ds-tag--default'
}

async function load() {
  failed.value = false
  loading.value = true
  try {
    providers.value = await configApi.listAIProviders()
  } catch (e) {
    failed.value = true
    showFailToast(errmsg(e, '加载失败'))
  } finally {
    loading.value = false
  }
}

async function toggleActive(p: AIProvider) {
  switching.value = true
  try {
    await showConfirmDialog({
      title: p.is_active ? '停用模型服务' : '启用模型服务',
      message: `将${p.is_active ? '停用' : '启用'}「${p.name}」，影响全院问答。`,
      confirmButtonText: '确认修改',
    })
    await configApi.updateAIProvider(p.id, { is_active: !p.is_active })
    p.is_active = !p.is_active
  } catch (e) {
    if (e !== 'cancel') showFailToast(errmsg(e, '切换失败'))
  } finally {
    switching.value = false
  }
}

const testingId = ref<number | null>(null)
const testedIds = ref<Set<number>>(new Set())

async function testConnectivity(p: AIProvider) {
  testingId.value = p.id
  try {
    const res = await configApi.testAIProvider(p.id)
    if (res.success) {
      showSuccessToast(`${res.detail}（${res.latency_ms}ms）`)
      testedIds.value.add(p.id)
    } else {
      showFailToast(res.detail)
      testedIds.value.delete(p.id)
    }
  } catch (e) {
    showFailToast(errmsg(e, '测试失败'))
    testedIds.value.delete(p.id)
  } finally {
    testingId.value = null
  }
}

onMounted(load)
</script>

<template>
  <main class="staff-page">
    <AppHeader title="模型服务" show-create @create="router.push({ name: 'staff-config-ai-provider-create' })" @back="router.back" />
    <div class="staff-content">
      <template v-if="providers.length && !failed">
        <StatRow :stats="heroStats" />
        <p class="staff-policy-note">上方为启用数量。主用服务首次输出前失败时，按优先级切换备用服务。</p>
      </template>
      <DsSearchBox v-model="search" placeholder="搜索名称或模型" />
      <div v-if="loading" class="staff-state">加载中…</div>
      <div v-else-if="failed" class="staff-state" role="alert">
        模型服务加载失败
        <button class="ds-btn ds-btn--secondary" @click="load">重新加载</button>
      </div>
      <template v-else-if="sections.length">
        <section v-for="s in sections" :key="s.type" class="staff-provider">
          <div class="staff-line mb-2">
            <h2 class="staff-group-title"><component :is="s.icon" :size="18" />{{ s.label }}</h2>
            <span :class="{ 'staff-warning': !s.activeCount }">{{ s.activeCount ? s.activeCount + ' 条生效' : '暂无启用服务' }}</span>
          </div>
          <div class="staff-panel">
            <article v-for="item in s.items" :key="item.provider.id" class="staff-row">
              <button class="ds-list-item__content text-left" @click="router.push({ name: 'staff-config-ai-provider-edit', params: { id: item.provider.id } })">
                <span class="ds-list-item__title">{{ item.provider.name }} <Pencil class="inline text-icon-tertiary" :size="13" /></span>
                <span class="ds-list-item__meta">
                  <span :class="roleClass(item)">{{ roleLabel(item) }}</span>
                  <span>{{ item.provider.model_name }}</span>
                  <span v-if="item.provider.dimension">维度 {{ item.provider.dimension }}</span>
                  <span v-if="item.role !== 'main'">优先级 {{ item.provider.priority }}</span>
                </span>
              </button>
              <button class="staff-test" type="button" aria-label="测试连通性" :disabled="testingId === item.provider.id" @click="testConnectivity(item.provider)">
                <CheckCheck v-if="testedIds.has(item.provider.id)" :size="16" />
                <Plug v-else :size="16" />
                {{ testingId === item.provider.id ? '测试中' : testedIds.has(item.provider.id) ? '已连通' : '测试' }}
              </button>
              <label class="ds-switch">
                <input type="checkbox" class="ds-switch__input" :checked="item.provider.is_active" :aria-label="item.provider.name" :disabled="switching" @click.prevent="toggleActive(item.provider)">
                <span class="ds-switch__track"><span class="ds-switch__thumb" /></span>
              </label>
            </article>
          </div>
        </section>
      </template>
      <div v-else class="staff-state">
        {{ providers.length ? '没有匹配的模型服务' : '还没有模型服务' }}
        <button v-if="!providers.length" class="ds-btn ds-btn--primary" @click="router.push({ name: 'staff-config-ai-provider-create' })">新建模型服务</button>
      </div>
    </div>
  </main>
</template>
