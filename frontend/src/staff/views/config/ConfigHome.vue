<script setup lang="ts">
import { computed } from 'vue'
import {
  BookSearch, Building2, ChevronRight, FileClock, FileText, KeyRound, ListFilter,
  MessagesSquare, Server, ShieldCheck, ShieldEllipsis, Users, Wallpaper,
} from '@lucide/vue'
import { useAuthStore } from '@/stores/auth'
import { SUPER_ADMIN_ROLE } from '@/shared/constants/roles'

const auth = useAuthStore()
const isSuper = computed(() => auth.user?.role === SUPER_ADMIN_ROLE)
const groups = computed(() => [
  {
    title: '组织与人员',
    rows: [
      { name: 'accounts', label: '人员管理', icon: Users },
      { name: 'invite-codes', label: '邀请码管理', icon: KeyRound },
      { name: 'departments', label: '科室管理', icon: Building2, global: true },
    ],
  },
  {
    title: '问答设置',
    rows: [
      { name: 'rag', label: '知识检索', icon: BookSearch },
      { name: 'ai-providers', label: '模型服务', icon: Server, global: true },
      { name: 'prompts', label: '系统提示词', icon: FileText, global: true },
    ],
  },
  ...(isSuper.value ? [
    {
      title: '问答安全',
      rows: [
        { name: 'safety-policy', label: '安全策略总览', icon: ShieldCheck },
        { name: 'safety-rules', label: '安全规则', icon: ListFilter },
        { name: 'sensitive-words', label: '敏感词', icon: ShieldEllipsis },
        { name: 'safety-messages', label: '安全提示语', icon: MessagesSquare },
      ],
    },
    {
      title: '系统管理',
      rows: [
        { name: 'brand', label: '医院品牌', icon: Wallpaper },
        { name: 'audit-logs', label: '审计日志', icon: FileClock },
      ],
    },
  ] : []),
])
</script>

<template>
  <main>
    <header class="staff-heading staff-line">
      <h1>管理</h1>
      <span>{{ isSuper ? '全院管理' : '科室管理' }}</span>
    </header>
    <div class="staff-content">
      <section v-for="group in groups" :key="group.title">
        <h2>{{ group.title }}</h2>
        <div class="staff-panel">
          <template v-for="row in group.rows" :key="row.name">
            <RouterLink v-if="isSuper || !('global' in row)" class="staff-row" :to="{ name: 'staff-config-' + row.name }">
              <component :is="row.icon" :size="20" />
              <span class="grow">{{ row.label }}</span>
              <small v-if="row.name === 'rag' && !isSuper">全院 · 只读</small>
              <ChevronRight :size="17" />
            </RouterLink>
          </template>
        </div>
      </section>
    </div>
  </main>
</template>
