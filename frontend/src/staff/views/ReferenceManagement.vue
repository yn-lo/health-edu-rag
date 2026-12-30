<script setup lang="ts">
/**
 * 跨科室引用管理
 * API: wikiApi.applyReference/listReferences/revokeReference
 * 设计原则：移动优先、引用申请需源科室管理员审批、源文章变动提示
 */
import { ref, computed, onMounted, onUnmounted, watch } from 'vue'
import { usePageBack } from '@/shared/composables/usePageBack'
import {
  Plus, ChevronRight, ArrowRight,
  FileText, Building2,
  AlertTriangle,
} from '@lucide/vue'
import { useDsToast, useDsDialog } from '@/shared/composables'
import { AppHeader, DsPopup } from '@/shared/components'
import DsSearchBox from '@/shared/components/DsSearchBox.vue'
import StaffPager from '@/staff/components/StaffPager.vue'
import { wikiApi, usePagedList, fmtDateTime, timeAgo } from '@/shared'
import { errmsg } from '@/shared/api/client'
import { useAuthStore } from '@/stores/auth'
import { ADMIN_ROLES, SUPER_ADMIN_ROLE } from '@/shared/constants/roles'
import type { ArticleReference, ReferenceStatus, ArticlePublic } from '@/shared'

const { goBack } = usePageBack('/staff/articles')
const authStore = useAuthStore()
const { showSuccessToast, showFailToast } = useDsToast()
const { showConfirmDialog } = useDsDialog()

/** 仅科室管理员/超管可审批、撤销（后端 assertCanReviewReference 强校验）。 */
const canReview = computed(() => Boolean(authStore.user && ADMIN_ROLES.includes(authStore.user.role)))
/** 超管无主科室：后端不按方向过滤，UI 需展示双向信息并隐藏方向统计。 */
const isSuperAdmin = computed(() => authStore.user?.role === SUPER_ADMIN_ROLE)

// ===== 列表数据 =====
const references = ref<ArticleReference[]>([])
const total = ref(0)
const loading = ref(false)
const search = ref('')
const filterStatus = ref<'pending' | 'approved' | 'rejected' | 'revoked' | 'all'>('all')
const filterDirection = ref<'outgoing' | 'incoming'>('outgoing')
const page = ref(1)
const PAGE_SIZE = 20

// 搜索走后端过滤（覆盖全部分页）；防抖避免逐字请求。
let searchTimer: number | undefined
watch(search, () => {
  window.clearTimeout(searchTimer)
  searchTimer = window.setTimeout(() => {
    page.value = 1
    void load()
  }, 300)
}, { flush: 'sync' })
onUnmounted(() => window.clearTimeout(searchTimer))

const failed = ref(false)

// ===== 按状态筛选 =====
const statusChips: { value: 'pending' | 'approved' | 'rejected' | 'revoked' | 'all'; label: string }[] = [
  { value: 'all', label: '全部' },
  { value: 'pending', label: '待审批' },
  { value: 'approved', label: '已引用' },
  { value: 'rejected', label: '已驳回' },
  { value: 'revoked', label: '已撤销' },
]

const statusLabel: Record<string, string> = {
  pending: '待审批',
  approved: '已引用',
  rejected: '已驳回',
  revoked: '已撤销',
}

const statusTagVariant: Record<string, string> = {
  pending: 'ds-tag--warning',
  approved: 'ds-tag--success',
  rejected: 'ds-tag--default',
  revoked: 'ds-tag--default',
}

/** 源文章状态提示文案 */
function sourceArticleWarning(status: string): string {
  switch (status) {
    case 'archived': return '源文章已归档'
    case 'deleted': return '源文章已删除'
    case 'draft': return '源文章已变为草稿'
    case 'pending': return '源文章待审核'
    default: return ''
  }
}

// ===== 加载列表 =====
/** 请求序号：搜索/翻页/筛选并发时丢弃过期响应，避免旧页覆盖新页。 */
let loadSeq = 0
async function load() {
  const seq = ++loadSeq
  failed.value = false
  loading.value = true
  try {
    const params: {
      status?: ReferenceStatus
      direction: 'outgoing' | 'incoming'
      search?: string
      page: number
      page_size: number
    } = { direction: filterDirection.value, page: page.value, page_size: PAGE_SIZE }
    if (filterStatus.value !== 'all') params.status = filterStatus.value
    if (search.value.trim()) params.search = search.value.trim()
    const res = await wikiApi.listReferences(params)
    if (seq !== loadSeq) return
    references.value = res.items
    total.value = res.total
  } catch (e) {
    if (seq === loadSeq) {
      failed.value = true
      showFailToast(errmsg(e, '加载失败'))
    }
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

function onDirectionChange(dir: 'outgoing' | 'incoming') {
  filterDirection.value = dir
  filterStatus.value = 'all'
  page.value = 1
  load()
}

function onStatusChange(status: 'pending' | 'approved' | 'rejected' | 'revoked' | 'all') {
  filterStatus.value = status
  page.value = 1
  load()
}

// ===== 申请引用文章 =====
const showArticlePicker = ref(false)
const articleSearch = ref('')
const {
  items: filteredArticles, loading: articlesLoading, failed: pickerFailed,
  page: pickerPage, total: pickerTotal, load: loadPublicArticles,
} = usePagedList<ArticlePublic>({
  pageSize: PAGE_SIZE,
  fetcher: wikiApi.listReferenceableArticles,
  search: articleSearch,
  match: (a, q) => a.title.toLowerCase().includes(q) || a.department_name.toLowerCase().includes(q),
})
const applying = ref(false)

function openArticlePicker() {
  articleSearch.value = ''
  pickerPage.value = 1
  showArticlePicker.value = true
  loadPublicArticles()
}

async function selectAndApply(a: ArticlePublic) {
  const deptId = authStore.user?.dept_id
  if (!deptId) {
    showFailToast('无法获取您的科室信息，请重新登录')
    return
  }
  try {
    await showConfirmDialog({
      title: '申请引用文章',
      message: `申请将「${a.title}」引用到本科室知识库？源科室审批通过后生效。`,
      confirmButtonText: '申请引用',
      cancelButtonText: '取消',
    })
  } catch (e) {
    if (e === 'cancel') return
    throw e
  }
  applying.value = true
  try {
    await wikiApi.applyReference({
      article_id: a.id,
      target_dept_id: deptId,
    })
    showSuccessToast('引用申请已提交，等待源科室审批')
    showArticlePicker.value = false
    search.value = ''
    window.clearTimeout(searchTimer)
    filterDirection.value = 'incoming'
    filterStatus.value = 'pending'
    page.value = 1
    await load()
  } catch (e) {
    showFailToast(errmsg(e, '引用失败'))
  } finally {
    applying.value = false
  }
}

// ===== 撤销 =====
async function revoke(r: ArticleReference) {
  try {
    await showConfirmDialog({
      title: '撤销引用',
      message: `撤销「${r.article_title}」对「${r.target_dept_name}」的引用授权？撤销后该科室将无法继续引用。`,
      confirmButtonText: '撤销',
      danger: true,
      cancelButtonText: '取消',
    })
  } catch (e) {
    if (e === 'cancel') return
    throw e
  }
  try {
    await wikiApi.revokeReference(r.id)
    showSuccessToast('已撤销')
    await load()
  } catch (e) {
    showFailToast(errmsg(e, '操作失败'))
  }
}

// ===== 审批（仅源科室管理员可操作，后端强校验） =====
async function approve(r: ArticleReference) {
  try {
    await showConfirmDialog({
      title: '通过引用申请',
      message: `允许「${r.target_dept_name}」引用「${r.article_title}」？`,
      confirmButtonText: '通过',
      cancelButtonText: '取消',
    })
  } catch (e) {
    if (e === 'cancel') return
    throw e
  }
  try {
    await wikiApi.approveReference(r.id)
    showSuccessToast('已通过')
    await load()
  } catch (e) {
    showFailToast(errmsg(e, '操作失败'))
  }
}

async function reject(r: ArticleReference) {
  try {
    await showConfirmDialog({
      title: '驳回引用申请',
      message: `驳回「${r.target_dept_name}」对「${r.article_title}」的引用申请？`,
      confirmButtonText: '驳回',
      danger: true,
      cancelButtonText: '取消',
    })
  } catch (e) {
    if (e === 'cancel') return
    throw e
  }
  try {
    // 后端 reason 必填：使用固定原因，避免弹出输入组件破坏当前交互。
    await wikiApi.rejectReference(r.id, '源科室未同意引用')
    showSuccessToast('已驳回')
    await load()
  } catch (e) {
    showFailToast(errmsg(e, '操作失败'))
  }
}

// ===== 详情弹窗 =====
const showDetail = ref(false)
const detailRef = ref<ArticleReference | null>(null)

function viewDetail(r: ArticleReference) {
  detailRef.value = r
  showDetail.value = true
}

// ===== 分页 =====
const totalPages = computed(() => Math.max(1, Math.ceil(total.value / PAGE_SIZE)))
function goPage(p: number) {
  if (p < 1 || p > totalPages.value) return
  page.value = p
  load()
}

onMounted(() => {
  load()
})
</script>

<template>
  <main class="staff-page">
    <AppHeader title="跨科室引用" @back="goBack">
      <template #right>
        <button v-if="!isSuperAdmin" class="ds-icon-btn ds-icon-btn--sm ds-icon-btn--brand" aria-label="引用文章" @click="openArticlePicker">
          <Plus :size="17" />引用
        </button>
      </template>
    </AppHeader>
    <div class="staff-content">
      <div v-if="!isSuperAdmin" class="staff-options staff-segment">
        <button :aria-pressed="filterDirection === 'outgoing'" @click="onDirectionChange('outgoing')">他科引用本科</button>
        <button :aria-pressed="filterDirection === 'incoming'" @click="onDirectionChange('incoming')">本科引用他科</button>
      </div>
      <DsSearchBox v-model="search" placeholder="搜索文章或科室" />
      <div class="staff-tabs staff-library-tabs mt-2">
        <button v-for="opt in statusChips" :key="opt.value" :aria-pressed="filterStatus === opt.value" @click="onStatusChange(opt.value)">{{ opt.label }}</button>
      </div>
      <div v-if="loading" class="staff-state" role="status">加载中…</div>
      <div v-else-if="failed" class="staff-state" role="alert">
        引用记录加载失败
        <button class="ds-btn ds-btn--secondary" @click="load">重新加载</button>
      </div>
      <div v-else-if="!references.length" class="staff-panel staff-state mt-4">
        <span class="staff-icon mint"><Building2 :size="20" /></span>
        {{ search ? '没有匹配的引用记录' : filterDirection === 'outgoing' ? '暂无被引用记录' : '暂无引用记录，点击右上角引用公开文章' }}
      </div>
      <section v-else class="mt-5">
        <h2>引用记录 · {{ total }} 条</h2>
        <button v-for="r in references" :key="r.id" class="staff-panel staff-reference" @click="viewDetail(r)">
          <span class="staff-line">
            <span class="ds-tag" :class="statusTagVariant[r.status]">{{ statusLabel[r.status] }}</span>
            <span class="ml-auto">{{ timeAgo(r.created_at) }}</span>
            <ChevronRight :size="16" />
          </span>
          <strong>{{ r.article_title }}</strong>
          <span class="staff-transfer">
            <span>{{ r.source_dept_name }}</span><ArrowRight :size="17" /><span>{{ r.target_dept_name }}</span>
          </span>
          <span class="staff-meta">申请人 {{ r.applicant_name }}</span>
          <span v-if="r.status === 'approved' && r.source_article_status && r.source_article_status !== 'published'" class="staff-warning">
            <AlertTriangle :size="14" class="inline" /> {{ sourceArticleWarning(r.source_article_status) }}
          </span>
        </button>
        <StaffPager :page="page" :total="total" :page-size="PAGE_SIZE" @change="goPage" />
      </section>
    </div>
    <DsPopup v-model:show="showDetail">
      <div v-if="detailRef" class="staff-sheet" role="dialog" aria-label="引用详情" :inert="!showDetail">
        <h3>{{ detailRef.article_title }}</h3>
        <span class="ds-tag" :class="statusTagVariant[detailRef.status]">{{ statusLabel[detailRef.status] }}</span>
        <p v-if="detailRef.status === 'approved' && detailRef.source_article_status && detailRef.source_article_status !== 'published'" class="staff-notice mt-3">
          {{ sourceArticleWarning(detailRef.source_article_status) }}，引用可能已失效
        </p>
        <dl class="staff-info mt-4 bg-[var(--bg-base-secondary)] rounded-xl">
          <div><dt>源科室</dt><dd>{{ detailRef.source_dept_name }}</dd></div>
          <div><dt>目标科室</dt><dd>{{ detailRef.target_dept_name }}</dd></div>
          <div><dt>申请人</dt><dd>{{ detailRef.applicant_name }}</dd></div>
          <div><dt>申请时间</dt><dd>{{ fmtDateTime(detailRef.created_at) }}</dd></div>
        </dl>
        <div class="staff-commit">
          <template v-if="canReview && detailRef.status === 'pending' && (isSuperAdmin || filterDirection === 'outgoing')">
            <button class="ds-btn ds-btn--secondary staff-urgent" @click="showDetail = false; reject(detailRef!)">驳回</button>
            <button class="ds-btn ds-btn--primary" @click="showDetail = false; approve(detailRef!)">通过</button>
          </template>
          <button v-else-if="canReview && detailRef.status === 'approved' && (isSuperAdmin || filterDirection === 'outgoing')" class="ds-btn ds-btn--danger-outline ds-btn--block" @click="showDetail = false; revoke(detailRef!)">撤销引用</button>
          <button v-else class="ds-btn ds-btn--secondary ds-btn--block" @click="showDetail = false">关闭</button>
        </div>
      </div>
    </DsPopup>
    <DsPopup v-model:show="showArticlePicker">
      <div class="staff-sheet" role="dialog" aria-label="选择公开文章" :inert="!showArticlePicker">
        <h3><span class="staff-icon mint"><FileText :size="18" /></span>选择公开文章</h3>
        <DsSearchBox v-model="articleSearch" placeholder="搜索标题或科室" />
        <div v-if="articlesLoading" class="staff-state">加载中…</div>
        <div v-else-if="pickerFailed" class="staff-state" role="alert">
          文章加载失败
          <button class="ds-btn ds-btn--secondary" @click="loadPublicArticles">重新加载</button>
        </div>
        <div v-else-if="!filteredArticles.length" class="staff-state">{{ articleSearch ? '没有匹配文章' : '暂无公开可引用文章' }}</div>
        <div v-else class="staff-picker">
          <button v-for="a in filteredArticles" :key="a.id" class="staff-row" :disabled="applying" @click="selectAndApply(a)">
            <span class="grow">{{ a.title }}<small>{{ a.department_name }}</small></span>
            <Plus :size="19" />
          </button>
        </div>
        <div v-if="!articlesLoading && !pickerFailed && pickerTotal > PAGE_SIZE" class="staff-line">
          <button class="staff-link" :disabled="pickerPage === 1" @click="pickerPage--; loadPublicArticles()">上一页</button>
          <span>{{ pickerPage }} / {{ Math.ceil(pickerTotal / PAGE_SIZE) }}</span>
          <button class="staff-link" :disabled="pickerPage * PAGE_SIZE >= pickerTotal" @click="pickerPage++; loadPublicArticles()">下一页</button>
        </div>
        <div class="staff-commit">
          <button class="ds-btn ds-btn--secondary ds-btn--block" @click="showArticlePicker = false">取消</button>
        </div>
      </div>
    </DsPopup>
  </main>
</template>
