<script setup lang="ts">
import { computed } from 'vue'
import { BookOpen, LayoutDashboard, Settings, User } from '@lucide/vue'
import BottomNavLayout from './BottomNavLayout.vue'
import { useAuthStore } from '@/stores/auth'
import { ADMIN_ROLES } from '@/shared/constants/roles'

const auth = useAuthStore()
const tabs = [
  { key: 'dashboard', label: '工作台', iconComponent: LayoutDashboard, routeName: 'staff-dashboard' },
  { key: 'articles', label: '知识库', iconComponent: BookOpen, routeName: 'staff-articles' },
  { key: 'admin', label: '管理', iconComponent: Settings, routeName: 'staff-config-home' },
  { key: 'profile', label: '我的', iconComponent: User, routeName: 'staff-profile' },
]
const navItems = computed(() => tabs
  .filter(tab => tab.key !== 'admin' || (auth.user && ADMIN_ROLES.includes(auth.user.role)))
  .map(tab => ({ ...tab, routeNames: [tab.routeName] })))
</script>

<template>
  <BottomNavLayout :items="navItems" default-active="dashboard" />
</template>
