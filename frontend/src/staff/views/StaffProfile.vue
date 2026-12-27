<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { Info, KeyRound, Pencil } from '@lucide/vue'
import { useAuthStore } from '@/stores/auth'
import { MenuList, MenuRow } from '@/shared/components'
import { ROLE_LABEL, DEFAULT_STAFF_LABEL, type UserRole } from '@/shared/constants/roles'
import { useProfileSummary, useDsToast, errmsg } from '@/shared'
import type { MenuItem } from '@/shared'
import { fmtUserId } from '@/shared'

const router = useRouter()
const authStore = useAuthStore()

const { profileSummary } = useProfileSummary()
const { showFailToast } = useDsToast()

const user = computed(() => authStore.user)

const userName = computed(() => user.value?.username ?? '医护')
const firstChar = computed(() => userName.value.charAt(0).toUpperCase())

const titleText = computed(() => {
  const role = user.value?.role as UserRole | undefined
  return role ? (ROLE_LABEL[role] ?? DEFAULT_STAFF_LABEL) : DEFAULT_STAFF_LABEL
})

const staffId = computed(
  () => `账号 ID ${fmtUserId(authStore.user?.id ?? 0)}`,
)


const menuItems: MenuItem[] = [
  { icon: Pencil, label: '编辑资料', routeName: 'staff-edit-profile' },
  { icon: KeyRound, label: '修改密码', routeName: 'staff-change-password' },
  { icon: Info, label: '关于我们', routeName: 'about-us' },
]

onMounted(async () => {
  try {
    await authStore.fetchProfile()
  } catch (e) {
    showFailToast(errmsg(e, '资料更新失败'))
  }
})

function goMenu(routeName: string) {
  if (routeName === 'about-us') {
    // ponytail:allow-location — 跨 MPA 跳转，折中
    window.location.href = '/about'
    return
  }
  router.push({ name: routeName })
}

async function handleLogout() {
  await authStore.logout()
  window.location.href = '/login' // ponytail:allow-location 跨 MPA 跳转
}
</script>

<template>
  <main class="staff-home">
    <header class="staff-heading"><h1>我的</h1></header>
    <div class="staff-content">
      <section class="staff-panel staff-profile">
        <div class="staff-row">
          <span class="staff-avatar">{{ firstChar }}</span>
          <div class="grow min-w-0">
            <h2>{{ userName }}</h2>
            <small>{{ titleText }} · {{ staffId }}</small>
          </div>
        </div>
        <div v-if="profileSummary.length" class="staff-row flex-wrap">
          <span v-for="line in profileSummary" :key="line.text" class="flex items-center gap-2 text-body-sm text-text-secondary">
            <component :is="line.icon" :size="16" />{{ line.text }}
          </span>
        </div>
      </section>
      <section>
        <h2>账户与设置</h2>
        <MenuList>
          <MenuRow v-for="item in menuItems" :key="item.label" :icon="item.icon" :label="item.label" @click="goMenu(item.routeName)" />
        </MenuList>
      </section>
      <button class="staff-panel staff-logout" @click="handleLogout">退出登录</button>
    </div>
  </main>
</template>
