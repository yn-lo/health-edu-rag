<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import ChatHistoryDrawer from '@/chat/components/ChatHistoryDrawer.vue'
import { useRouter } from 'vue-router'
import { ChevronLeft, MessageCircle, Info, KeyRound, Pencil } from '@lucide/vue'
import { useAuthStore } from '@/stores/auth'
import { MenuList, MenuRow, ProfileSummaryCard } from '@/shared/components'
import { useProfileSummary } from '@/shared'
import type { MenuItem } from '@/shared'
import ReadingSize from '@/shared/components/ReadingSize.vue'
import ReadingList from '@/chat/components/ReadingList.vue'
import { fmtUserId } from '@/shared'

const router = useRouter()
const authStore = useAuthStore()
const historyOpen = ref(false)

const { profileSummary } = useProfileSummary()

const userName = computed(() => authStore.user?.username ?? '用户')
const firstChar = computed(() => userName.value.charAt(0).toUpperCase())

const patientId = computed(() => `ID: ${fmtUserId(authStore.user?.id ?? 0)}`)

const menuItems: MenuItem[] = [
  { icon: Pencil, label: '编辑资料', routeName: 'chat-edit-profile' },
  { icon: KeyRound, label: '修改密码', routeName: 'chat-change-password' },
  { icon: Info, label: '关于我们', routeName: 'about-us' },
]

onMounted(() => {
  authStore.fetchProfile()
})

function goMenu(routeName: string) {
  router.push({ name: routeName })
}

async function handleLogout() {
  await authStore.logout()
  // ponytail:allow-location 跨 MPA 跳转（chat → 登录页），非 SPA 内部路由
  window.location.href = '/login'
}
</script>

<template>
  <main class="care-profile">
    <header class="care-top">
      <button class="care-icon" aria-label="返回" @click="router.back()"><ChevronLeft :size="23" /></button>
      <h1>个人中心</h1>
    </header>
    <section class="care-profile-card">
      <span>{{ firstChar }}</span>
      <div><h2>{{ userName }}</h2><p class="care-muted">{{ patientId }}</p></div>
    </section>
    <ProfileSummaryCard :lines="profileSummary" />
    <section class="care-panel care-settings care-between">
      <ReadingSize>字号与关怀模式</ReadingSize>
      <ReadingList />
    </section>
    <MenuList>
      <MenuRow :icon="MessageCircle" label="我的对话" @click="historyOpen = true" />
      <MenuRow v-for="item in menuItems" :key="item.label" :icon="item.icon" :label="item.label" @click="goMenu(item.routeName)" />
    </MenuList>
    <ChatHistoryDrawer v-model:visible="historyOpen"
      @select="id => router.push({ name: 'chat-conversation', params: { id } })" @new-chat="goMenu('chat-home')" />
    <button class="care-signout care-panel" @click="handleLogout">退出登录</button>
  </main>
</template>
