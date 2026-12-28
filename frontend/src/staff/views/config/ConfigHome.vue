<script setup lang="ts">
import { computed } from 'vue'
import {
  BookSearch, Building2, ChevronRight, FileClock, FileText, KeyRound, ListFilter,
  MessageCircleQuestionMark, MessagesSquare, Server, ShieldCheck, ShieldEllipsis, Users, Wallpaper,
} from '@lucide/vue'
import { useBrandStore } from '@/stores/brand'
import { useAuthStore } from '@/stores/auth'
import { SUPER_ADMIN_ROLE } from '@/shared/constants/roles'

const auth = useAuthStore()
const brand = useBrandStore()
const isSuper = computed(() => auth.user?.role === SUPER_ADMIN_ROLE)
const organization = computed(() => [
  { name: 'accounts', label: '人员管理', icon: Users, color: '' },
  { name: 'invite-codes', label: '邀请码管理', icon: KeyRound, color: 'mint' },
  ...(isSuper.value ? [{ name: 'departments', label: '科室管理', icon: Building2, color: 'violet' }] : []),
])
const groups = computed(() => [
  {
    title: '问答设置', color: '',
    rows: [
      { name: 'home-questions', label: '首页推荐问题', icon: MessageCircleQuestionMark },
      { name: 'rag', label: '知识检索', icon: BookSearch },
      ...(isSuper.value ? [
        { name: 'ai-providers', label: '模型服务', icon: Server },
        { name: 'prompts', label: '系统提示词', icon: FileText },
      ] : []),
    ],
  },
  ...(isSuper.value ? [
    {
      title: '问答安全', color: 'mint',
      rows: [
        { name: 'safety-policy', label: '安全策略总览', icon: ShieldCheck },
        { name: 'safety-rules', label: '安全规则', icon: ListFilter },
        { name: 'sensitive-words', label: '敏感词库', icon: ShieldEllipsis },
        { name: 'safety-messages', label: '安全话术', icon: MessagesSquare },
      ],
    },
    {
      title: '系统管理', color: 'violet',
      rows: [
        { name: 'brand', label: '医院品牌', icon: Wallpaper },
        { name: 'audit-logs', label: '审计日志', icon: FileClock },
      ],
    },
  ] : []),
])
</script>

<template>
  <main class="staff-home">
    <header class="staff-heading">
      <h1>管理</h1>
      <span class="staff-scope"><Building2 :size="16" />{{ isSuper ? '全院管理' : '科室管理' }}</span>
    </header>
    <div class="staff-content">
      <section class="staff-panel staff-org">
        <h2>组织与人员</h2>
        <p class="truncate">{{ brand.brand.org_name || brand.brand.name }}</p>
        <div>
          <RouterLink v-for="item in organization" :key="item.name" :to="{ name: 'staff-config-' + item.name }">
            <span class="staff-icon" :class="item.color"><component :is="item.icon" :size="23" /></span>
            {{ item.label }}
          </RouterLink>
        </div>
      </section>
      <section v-for="group in groups" :key="group.title">
        <h2>{{ group.title }}</h2>
        <div class="staff-panel">
          <RouterLink v-for="row in group.rows" :key="row.name" class="staff-row" :to="{ name: 'staff-config-' + row.name }">
            <span class="staff-icon" :class="group.color"><component :is="row.icon" :size="19" /></span>
            <span class="grow">{{ row.label }}</span>
            <span v-if="!isSuper" class="staff-meta">{{ row.name === 'home-questions' ? '本科室' : '全院 · 只读' }}</span>
            <ChevronRight :size="17" />
          </RouterLink>
        </div>
      </section>
    </div>
  </main>
</template>
