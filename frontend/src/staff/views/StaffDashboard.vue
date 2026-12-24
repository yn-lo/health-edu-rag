<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import {
  ChartNoAxesColumn, ChevronRight, ClipboardCheck, FilePenLine, Hospital,
  Link2, MessagesSquare, RefreshCw, SquarePen, TriangleAlert,
} from '@lucide/vue'
import { staffChatApi, wikiApi } from '@/shared'
import { ADMIN_ROLES, ROLE_LABEL, SUPER_ADMIN_ROLE } from '@/shared/constants/roles'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
const scope = computed(() => auth.user?.role === SUPER_ADMIN_ROLE ? '全院' : '本科室')
const first = { page: 1, page_size: 1 }
const tasks = computed(() => [
  {
    label: '未处理危机', icon: TriangleAlert, to: { name: 'staff-crisis-events' },
    getCount: () => staffChatApi.listCrisisEvents({ ...first, handled: false }),
  },
  ...(auth.user && ADMIN_ROLES.includes(auth.user.role) ? [{
    label: '待审文章', icon: ClipboardCheck, to: { name: 'staff-article-review' },
    getCount: () => wikiApi.listMyArticles({ ...first, status: 'pending' }),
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
  <main>
    <header class="staff-heading">
      <div class="staff-line">
        <strong class="staff-brand"><Hospital :size="21" />健康宣教</strong>
        <span v-if="auth.user" class="truncate">{{ auth.user.username }} · {{ ROLE_LABEL[auth.user.role] }}</span>
      </div>
      <h1>工作台</h1>
    </header>
    <div class="staff-content">
      <section aria-labelledby="tasks">
        <div class="staff-line">
          <h2 id="tasks">待处理</h2>
          <button class="staff-link" aria-label="刷新待办" :disabled="updating" @click="refresh">
            {{ updating ? '正在更新' : updated }} <RefreshCw :size="14" />
          </button>
        </div>
        <div class="staff-panel" aria-live="polite">
          <RouterLink
            v-for="task in tasks" :key="task.label" :to="task.to" class="staff-row"
            :class="{ 'staff-urgent': task.to.name === 'staff-crisis-events' && counts[task.label] }"
          >
            <component :is="task.icon" :size="21" />
            <div class="grow">
              {{ task.label }}
              <small v-if="task.to.name === 'staff-crisis-events'">{{ scope }} · {{ counts[task.label] ? '请优先查看' : '危机事件' }}</small>
            </div>
            <span v-if="counts[task.label] === null" class="staff-warning">加载失败</span>
            <b v-else>{{ counts[task.label] ?? '…' }}</b>
            <ChevronRight :size="17" />
          </RouterLink>
        </div>
      </section>
      <section>
        <h2>常用工具</h2>
        <div class="staff-panel staff-tools">
          <RouterLink :to="{ name: 'staff-article-create' }"><SquarePen />新建文章</RouterLink>
          <RouterLink :to="{ name: 'staff-references' }"><Link2 />跨科引用</RouterLink>
          <RouterLink :to="{ name: 'staff-feedback-stats' }"><ChartNoAxesColumn />患者反馈</RouterLink>
          <a href="/chat"><MessagesSquare />问答预览</a>
        </div>
      </section>
    </div>
  </main>
</template>
