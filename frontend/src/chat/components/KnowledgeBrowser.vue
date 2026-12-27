<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount, watch, nextTick } from 'vue'
import { BookOpen, ChevronLeft, ChevronDown, Search, X } from '@lucide/vue'
import { useRoute } from 'vue-router'
import { wikiApi, type ArticlePublic } from '@/shared'
import { useDepartments } from '@/chat/composables/useDepartments'
import { DsPullRefresh } from '@/shared/components'
import { useDsToast } from '@/shared/composables'
import { useChatStore } from '@/stores/chat'
import ReadingSize from '@/shared/components/ReadingSize.vue'
import DeptPickerPopup from './DeptPickerPopup.vue'
import KnowledgeListItem from './KnowledgeListItem.vue'
import ReadingList from './ReadingList.vue'

defineProps<{ embedded?: boolean }>()
const route = useRoute()
const chat = useChatStore()
const { showFailToast } = useDsToast()
const { departments, fetchDepartments, departmentError } = useDepartments({ autoFetch: false, filter: 'active' })

const PAGE_SIZE = 20
const SEARCH_DELAY = 300
const saved = chat.browse
const department = ref(saved.department)
const query = ref(saved.query)
const picker = ref(false)
const container = ref<HTMLElement>()
const tabs = ref<HTMLElement>()
const sentinel = ref<HTMLElement>()
const articles = ref<ArticlePublic[]>([])
const total = ref(0)
const loading = ref(true)
const refreshing = ref(false)
const appending = ref(false)
const failed = ref(false)
const more = computed(() => articles.value.length < total.value)
let page = 0
let sequence = 0
let timer: ReturnType<typeof setTimeout> | undefined
let observer: IntersectionObserver

function revealTab() {
  tabs.value?.querySelector('[aria-pressed=true]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
}

// 筛选和请求共享代次，迟到的结果不会覆盖新关键词或新科室。
async function load(mode: 'reset' | 'append' | 'refresh' | 'restore') {
  const seq = ++sequence
  clearTimeout(timer)
  observer.disconnect()
  loading.value = mode === 'reset' || mode === 'restore'
  refreshing.value = mode === 'refresh'
  appending.value = mode === 'append'
  failed.value = false
  const start = appending.value ? page + 1 : 1
  const last = mode === 'restore' ? saved.page : start
  const fetched: ArticlePublic[] = []
  try {
    for (let i = start; i <= last; i++) {
      const res = await wikiApi.listArticles({
        page: i, page_size: PAGE_SIZE,
        department_id: department.value || undefined, search: query.value.trim() || undefined,
      })
      if (seq !== sequence) return
      fetched.push(...res.items)
      page = i
      total.value = res.total
      if (i * PAGE_SIZE >= res.total) break
    }
    articles.value = mode === 'append' ? articles.value.concat(fetched) : fetched
  } catch {
    if (seq !== sequence) return
    if (mode === 'refresh') showFailToast('刷新失败，仍显示上次的文章')
    else failed.value = true
  } finally {
    if (seq === sequence) {
      loading.value = refreshing.value = appending.value = false
      await nextTick()
      if (seq === sequence && container.value) {
        if (mode === 'restore') container.value.scrollTop = saved.top
        if (mode === 'reset') container.value.scrollTop = 0
        if (sentinel.value && more.value && !failed.value) observer.observe(sentinel.value)
      }
    }
  }
}

watch([department, query], ([id], [prev]) => {
  sequence++
  clearTimeout(timer)
  observer.disconnect()
  articles.value = []
  page = 0
  failed.value = false
  total.value = 0
  loading.value = true
  if (id !== prev) {
    void load('reset')
    nextTick(revealTab)
  } else timer = setTimeout(() => load('reset'), SEARCH_DELAY)
})

onMounted(async () => {
  observer = new IntersectionObserver(entries => {
    if (entries.some(e => e.isIntersecting) && more.value && !loading.value && !appending.value && !refreshing.value && !failed.value) void load('append')
  }, { root: container.value, rootMargin: '120px' })
  void load('restore')
  await fetchDepartments()
  if (!departmentError.value && !departments.value.some(item => item.id === department.value)) department.value = 0
  await nextTick()
  revealTab()
})

onBeforeUnmount(() => {
  chat.browse = { department: department.value, query: query.value, page: Math.max(1, page), top: container.value!.scrollTop }
  sequence++
  clearTimeout(timer)
  observer.disconnect()
})
</script>

<template>
  <div class="care-browser" :class="{ 'care-shell': !embedded }">
    <header v-if="!embedded" class="care-top">
      <RouterLink class="care-icon" :to="{name: 'chat-home'}" aria-label="返回健康问答"><ChevronLeft :size="22" /></RouterLink>
      <h1>健康知识库</h1>
      <ReadingSize />
    </header>
    <div class="care-search-row">
      <label class="care-search">
        <Search :size="19" />
        <input v-model="query" type="search" placeholder="搜索文章" aria-label="搜索健康文章">
      </label>
      <ReadingList />
    </div>
    <div class="care-filter">
      <div ref="tabs" class="care-categories no-scrollbar" aria-label="科室分类">
        <button v-for="opt in departments" :key="opt.id" :aria-pressed="department === opt.id" @click="department = opt.id">
          {{ opt.name }}
        </button>
        <button v-if="departmentError" class="care-link" @click="fetchDepartments">重新加载科室</button>
      </div>
      <button class="care-icon" aria-label="选择浏览科室" @click="picker = true"><ChevronDown :size="19" /></button>
    </div>
    <div ref="container" class="care-results">
      <p v-if="query.trim() && !loading && !failed" class="care-muted mt-4" role="status">找到 {{ total }} 篇文章</p>
      <div v-if="loading" class="care-empty" role="status">正在查找文章…</div>
      <div v-else-if="failed && !articles.length" class="care-empty" role="alert">
        加载失败<button class="care-link" @click="load('reset')">重新加载</button>
      </div>
      <DsPullRefresh v-else :loading="refreshing" @refresh="load('refresh')">
        <div v-if="articles.length">
          <KnowledgeListItem v-for="article in articles" :key="article.id" :article="article" />
        </div>
        <div v-else class="care-empty">
          <BookOpen :size="32" />
          {{ query.trim() ? '未找到匹配的文章' : '暂无文章' }}
          <button v-if="department || query" class="care-link" @click="department = 0; query = ''"><X :size="16" />清除筛选</button>
          <RouterLink v-else class="care-link" :to="{ name: route.params.id ? 'chat-conversation' : 'chat-home', params: route.params }">返回健康问答</RouterLink>
        </div>
        <div ref="sentinel" class="care-paging" role="status">
          <button v-if="more" class="care-link" :disabled="appending" @click="load('append')">{{ appending ? '加载中…' : failed ? '重试加载' : '加载更多' }}</button>
          <span v-else-if="articles.length">已显示全部文章</span>
        </div>
      </DsPullRefresh>
    </div>
    <DeptPickerPopup v-model:show="picker" :departments="departments" :selected-id="department" @select="department = $event" />
  </div>
</template>
