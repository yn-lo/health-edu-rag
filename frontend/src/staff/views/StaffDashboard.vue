<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import {
  ChartNoAxesColumn, ChevronRight, ClipboardCheck, FilePenLine,
  Link2, MessagesSquare, RefreshCw, SquarePen, ShieldAlert,
} from '@lucide/vue'
import { staffChatApi, wikiApi } from '@/shared'
import { ADMIN_ROLES, ROLE_LABEL, SUPER_ADMIN_ROLE } from '@/shared/constants/roles'
import { useBrandStore } from '@/stores/brand'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
const brand = useBrandStore()
const scope = computed(() => auth.user?.role === SUPER_ADMIN_ROLE ? '全院' : '本科室')
const first = { page: 1, page_size: 1 }
const legacyReviewCount = ref(0)
const tasks = computed(() => [
  {
    label: '未处理危机', icon: ShieldAlert, to: { name: 'staff-crisis-events' },
    getCount: () => staffChatApi.listCrisisEvents({ ...first, handled: false }),
  },
  ...(auth.user && ADMIN_ROLES.includes(auth.user.role) ? [{
    label: '待审文章', icon: ClipboardCheck, to: { name: 'staff-article-review' },
    getCount: async () => {
      const result = await wikiApi.listMyArticles({ ...first, status: 'pending' })
      legacyReviewCount.value = result.legacy_review_count
      return result
    },
  }] : []),
  {
    label: '我的草稿', icon: FilePenLine, to: { name: 'staff-articles', query: { status: 'draft', only_mine: 'true' } },
    getCount: () => wikiApi.listMyArticles({ ...first, status: 'draft', only_mine: true }),
  },
])
const counts = ref<Record<string, number | null>>({})
const updating = ref(false)
const updated = ref('')

async function refresh() {
  if (updating.value) return
  updating.value = true
  counts.value = {}
  legacyReviewCount.value = 0
  await Promise.all(tasks.value.map(async task => {
    try {
      counts.value[task.label] = (await task.getCount()).total
    } catch {
      counts.value[task.label] = null
    }
  }))
  updated.value = Object.values(counts.value).includes(null)
    ? '部分未加载，重试'
    : '更新于 ' + new Date().toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
  updating.value = false
}

function onVisibilityChange() {
  if (!document.hidden) void refresh()
}
onMounted(() => {
  void refresh()
  document.addEventListener('visibilitychange', onVisibilityChange)
})
onUnmounted(() => document.removeEventListener('visibilitychange', onVisibilityChange))
</script>

<template>
  <main class="staff-home">
    <header class="staff-heading">
      <div class="min-w-0">
        <h1>工作台</h1>
        <p v-if="auth.user" class="truncate">{{ brand.brand.org_name || brand.brand.name }} · {{ ROLE_LABEL[auth.user.role] }}</p>
      </div>
      <RouterLink v-if="auth.user" :to="{ name: 'staff-profile' }" class="staff-avatar" :aria-label="auth.user.username + ' 的个人中心'">
        {{ auth.user.username.charAt(0).toUpperCase() }}
      </RouterLink>
    </header>
    <div class="staff-content">
      <section aria-labelledby="tasks">
        <div class="staff-line">
          <h2 id="tasks">待处理</h2>
          <button class="staff-link" aria-label="刷新待办" :disabled="updating" @click="refresh">
            {{ updating ? '正在更新' : updated }} <RefreshCw :size="14" />
          </button>
        </div>
        <div class="staff-tasks" aria-live="polite">
          <RouterLink
            v-for="task in tasks" :key="task.label" :to="task.to" class="staff-task staff-panel"
            :class="{ 'staff-crisis': task.to.name === 'staff-crisis-events' }"
          >
            <span class="staff-task-label">
              <component :is="task.icon" :size="19" />
              {{ task.label }}
            </span>
            <span v-if="counts[task.label] === null" class="staff-warning">加载失败</span>
            <b v-else>{{ counts[task.label] ?? '…' }}</b>
            <span v-if="task.to.name === 'staff-article-review' && legacyReviewCount" class="staff-meta pr-4">含历史复审 {{ legacyReviewCount }} 篇</span>
            <span v-if="task.to.name === 'staff-crisis-events'" class="staff-crisis-link" :class="{ urgent: counts[task.label] }">
              {{ scope }} · {{ counts[task.label] ? '优先查看' : '查看记录' }} <ChevronRight :size="15" />
            </span>
            <ChevronRight v-else :size="18" />
          </RouterLink>
        </div>
      </section>
      <section>
        <h2>常用工具</h2>
        <div class="staff-tools">
          <RouterLink :to="{ name: 'staff-article-create' }"><span class="staff-icon"><SquarePen /></span>新建文章</RouterLink>
          <RouterLink :to="{ name: 'staff-references' }"><span class="staff-icon mint"><Link2 /></span>跨科引用</RouterLink>
          <RouterLink :to="{ name: 'staff-feedback-stats' }"><span class="staff-icon amber"><ChartNoAxesColumn /></span>患者反馈</RouterLink>
          <a href="/chat"><span class="staff-icon violet"><MessagesSquare /></span>问答预览</a>
        </div>
      </section>
    </div>
  </main>
</template>
