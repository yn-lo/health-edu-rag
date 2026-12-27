<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount, nextTick, watch } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { ChevronLeft, Ellipsis, Share2, X, Bookmark, Heart, AlertTriangle, MessageCirclePlus, ArrowUp } from '@lucide/vue'
import { useReadingList } from '@/chat/composables/useReadingList'
import { useChatStore } from '@/stores/chat'
import { DsPopup } from '@/shared/components'
import ReadingSize from '@/shared/components/ReadingSize.vue'
import ReadAloud from '@/chat/components/ReadAloud.vue'
import MarkdownIt from 'markdown-it'
import { wikiApi, fmtDate, fmtCompact } from '@/shared'
import type { ArticleDetail as ArticleDetailType } from '@/shared'
import { sanitizeHtml } from '@/shared/utils/sanitize-html'
import { useDsToast, useFontScale } from '@/shared/composables'

const router = useRouter()
const route = useRoute()
const { showFailToast, showToast } = useDsToast()
const { scale, careMode } = useFontScale()

const articleId = computed(() => Number(route.params.id))
const article = ref<ArticleDetailType | null>(null)
const loading = ref(true)
const { list, bookmark, like } = useReadingList()
const more = ref(false)
const liked = computed(() => list.value.likes.includes(articleId.value))
const bookmarked = computed(() => list.value.bookmarks.some(item => item.id === articleId.value))
const failed = ref('')
const body = ref<HTMLElement>()
const scrollProgress = ref(0)
const showBackToTop = ref(false)

/** markdown-it 实例 */
const md = new MarkdownIt({ html: true, breaks: true, linkify: true })

/** 渲染后的正文（markdown-it 输出后经白名单消毒，防存储型 XSS） */
const renderedContent = computed(() => {
  if (!article.value) return ''
  return sanitizeHtml(md.render(article.value.content))
})

/** 估算阅读时长（按正文长度 / 300 字每分钟） */
const readTimeMinutes = computed(() => {
  if (!article.value?.content) return 1
  const text = article.value.content.replace(/<[^>]+>/g, '').replace(/\s+/g, '')
  return Math.max(1, Math.ceil(text.length / 300))
})

function goBack() {
  if (window.history.state?.back) router.back()
  else router.replace({ name: 'wiki-list' })
}

function ask() {
  const { id, title, version, department_id } = article.value!
  useChatStore().topic = { id, title, version, department_id }
  router.push({ name: 'chat-home' })
}

async function onShare() {
  try {
    if (navigator.share) {
      await navigator.share({ title: article.value!.title, url: window.location.href })
    } else if (navigator.clipboard) {
      await navigator.clipboard.writeText(window.location.href)
      showToast('文章链接已复制')
    } else showFailToast('请复制浏览器地址栏中的链接')
  } catch (e) {
    if (e instanceof DOMException && e.name === 'AbortError') return
    showFailToast('分享失败，请复制地址栏中的链接')
  }
}

/** 滚动监听：计算阅读进度 + 控制返回顶部按钮显隐 */
function handleScroll() {
  const scrollable = document.documentElement.scrollHeight - window.innerHeight
  scrollProgress.value = scrollable > 0 ? Math.min(100, Math.max(0, Math.round(window.scrollY / scrollable * 100))) : 0
  showBackToTop.value = window.scrollY > window.innerHeight * 1.5
}
watch([scale, careMode], handleScroll, { flush: 'post' })

function scrollToTop() {
  window.scrollTo({ top: 0, behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' })
}

async function load() {
  loading.value = true
  failed.value = ''
  try {
    const detail = await wikiApi.getArticleDetail(articleId.value)
    if (route.query.version !== undefined && String(detail.version) !== route.query.version) {
      failed.value = '引用的资料版本已变更，请重新提问'
      return
    }
    article.value = detail
  } catch {
    failed.value = '文章加载失败，请重试'
  } finally {
    loading.value = false
  }
  await nextTick()
  handleScroll()
}

onMounted(() => {
  window.scrollTo(0, 0)
  window.addEventListener('scroll', handleScroll, { passive: true })
  window.addEventListener('resize', handleScroll)
  void load()
})
onBeforeUnmount(() => {
  window.removeEventListener('scroll', handleScroll)
  window.removeEventListener('resize', handleScroll)
})
</script>

<template>
  <main class="care-article">
    <header class="care-top">
      <button class="care-icon" aria-label="返回" @click="goBack"><ChevronLeft :size="24" /></button>
      <h1>健康知识</h1>
      <ReadingSize />
      <button v-if="article" class="care-icon" aria-label="更多操作" @click="more = true"><Ellipsis :size="23" /></button>
      <div class="care-progress" :style="{ width: scrollProgress + '%' }" />
    </header>
    <p v-if="loading" class="care-empty" role="status">正在打开文章…</p>
    <div v-else-if="failed" class="care-empty" role="alert">
      {{ failed }}
      <button class="care-link" @click="load">重新加载</button>
      <button class="care-link" @click="goBack">返回</button>
    </div>
    <template v-else-if="article">
      <DsPopup v-if="more" v-model:show="more">
        <section class="care-sheet" role="dialog" aria-label="文章操作">
          <div class="care-between">
            <h2>文章操作</h2>
            <button class="care-icon" aria-label="关闭" @click="more = false"><X :size="21" /></button>
          </div>
          <button class="care-option" @click="more = false; onShare()">分享文章<Share2 :size="20" /></button>
          <button class="care-option" aria-label="点赞" :aria-pressed="liked" @click="like(article.id)">
            {{ liked ? '取消点赞' : '点赞' }}<Heart :size="20" :fill="liked ? 'currentColor' : 'none'" />
          </button>
        </section>
      </DsPopup>
      <article>
        <img v-if="article.cover_url" class="care-cover" @load="handleScroll" :src="article.cover_url" :alt="article.title">
        <h2>{{ article.title }}</h2>
        <div class="care-entry-meta">
          <span>{{ article.department_name }}</span>
          <span v-if="article.author_name">{{ article.author_name }}</span>
          <time v-if="article.published_at" :datetime="article.published_at">{{ fmtDate(article.published_at) }}</time>
          <span>约 {{ readTimeMinutes }} 分钟</span>
          <span v-if="article.view_count">{{ fmtCompact(article.view_count) }} 次阅读</span>
        </div>
        <div ref="body">
          <aside v-if="article.applicable_population || article.summary">
            <p v-if="article.applicable_population">适用人群 {{ article.applicable_population }}</p>
            <p v-if="article.summary">{{ article.summary }}</p>
          </aside>
          <div class="markdown-body" v-html="renderedContent" />
        </div>
        <p class="care-article-note"><AlertTriangle :size="18" />以上内容仅供参考，不作为医疗建议。如有疑问，请咨询您的医护人员。</p>
      </article>
      <button v-if="showBackToTop" class="care-icon care-to-top" aria-label="返回顶部" @click="scrollToTop"><ArrowUp :size="21" /></button>
      <footer class="care-article-actions">
        <ReadAloud :text="() => article!.title + '。' + body!.innerText" />
        <button :aria-pressed="bookmarked" aria-label="收藏" @click="bookmark(article)">
          <Bookmark :size="22" :fill="bookmarked ? 'currentColor' : 'none'" /><span class="care-label">{{ bookmarked ? '已收藏' : '收藏' }}</span>
        </button>
        <button class="care-ask" @click="ask"><MessageCirclePlus :size="20" />针对本文提问</button>
      </footer>
    </template>
  </main>
</template>
