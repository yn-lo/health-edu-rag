<script setup lang="ts">
/**
 * 医护端文章编辑/创建表单 — 像素级还原 design/pages/article-form.html
 * 标题 + 科室选择 + 标签 + 摘要 + TipTap 富文本编辑器 + 底部操作栏
 * API: wikiApi.createArticle() + wikiApi.updateArticle() + wikiApi.submitArticle()
 */
import { ref, computed, onMounted, onUnmounted, useTemplateRef } from 'vue'
import { onBeforeRouteLeave, useRouter, useRoute } from 'vue-router'
import { ChevronDown, Trash2 } from '@lucide/vue'
import { EditorContent } from '@tiptap/vue-3'
import { useDsToast, useDsDialog } from '@/shared/composables'
import { AppHeader } from '@/shared/components'
import { wikiApi, useDepartmentOptions, stripHtml } from '@/shared'
import { errmsg } from '@/shared/api/client'
import { useAuthStore } from '@/stores/auth'
import { ADMIN_ROLES, SUPER_ADMIN_ROLE } from '@/shared/constants/roles'
import { CONTENT_RISK_DEFAULT } from '@/shared/constants/wiki'
import { useArticleEditor } from '@/staff/composables/useArticleEditor'
import ArticleEditorToolbar from '@/staff/components/ArticleEditorToolbar.vue'
import ArticleChunksPanel from '@/staff/components/ArticleChunksPanel.vue'
import ArticleMetaFields from '@/staff/components/ArticleMetaFields.vue'
import type { ArticleStatus, ArticleChunk, ContentRisk } from '@/shared'

const router = useRouter()
const route = useRoute()
const { showSuccessToast, showFailToast } = useDsToast()
const { showConfirmDialog, dialogState } = useDsDialog()
const authStore = useAuthStore()

/** 当前用户是否为管理员（科室管理员/系统管理员可跳过审核直接发布） */
const isAdmin = computed(() => {
 const role = authStore.user?.role
 return !!role && (ADMIN_ROLES as readonly string[]).includes(role)
})

/** 是否超管：超管可写任意科室文章，其余医护/科室管理员仅能写本科室 */
const isSuperAdmin = computed(() => authStore.user?.role === SUPER_ADMIN_ROLE)
/** 当前用户主科室 ID（医护/科室管理员仅能在此科室创作） */
const ownDeptId = computed(() => authStore.user?.dept_id ?? null)
/** 科室选择器可选范围：超管可见全部科室，其余只可见本科室 */
const allowedDepartments = computed(() =>
 isSuperAdmin.value
 ? departmentOptions.value
 : departmentOptions.value.filter((o) => o.id === ownDeptId.value),
)

const title = ref('')
const departmentId = ref<number | null>(null)
const summary = ref('')
const fileInput = useTemplateRef<HTMLInputElement>('fileInput')
const { content, editor, uploading, pickImage, onImageSelected } = useArticleEditor(fileInput)
/** 知识来源（可空，用于复审追溯与检索可见性） */
const source = ref('')
/** 适用人群（可空，如"高血压患者""孕产妇"） */
const applicablePopulation = ref('')
/** 有效期至（日期选择值 YYYY-MM-DD；空字符串表示未设置/清空） */
const validUntil = ref('')
/** 内容风险等级（high 逾期后退出检索） */
const contentRisk = ref<ContentRisk>(CONTENT_RISK_DEFAULT)
const saving = ref(false)
const { options: departmentOptions, load: loadDepartments, error: departmentError } = useDepartmentOptions()
/** 编辑模式下的文章状态（决定是否显示删除按钮） */
const articleStatus = ref<ArticleStatus | null>(null)
/** 编辑模式下加载到的文章版本号（更新时回传启用乐观锁，防并发编辑丢失更新） */
const articleVersion = ref<number | null>(null)
/** 加载时的正文快照 — 用于判断已发布文章正文是否被改动 */
const originalContent = ref('')
const reviewComment = ref<string | null>(null)
const snapshot = computed(() => JSON.stringify([
  title.value, departmentId.value, summary.value, content.value, source.value,
  applicablePopulation.value, validUntil.value, contentRisk.value,
]))
const saved = ref(snapshot.value)
const dirty = computed(() => saved.value !== snapshot.value)

onBeforeRouteLeave(async () => {
  if (!dirty.value) return true
  if (dialogState.value.visible || saving.value) return false
  try {
    await showConfirmDialog({
      title: '放弃未保存的修改？',
      message: '离开后将丢失本次修改。可继续编辑并保存后再离开。',
      confirmButtonText: '放弃修改', cancelButtonText: '继续编辑', danger: true,
    })
    return true
  } catch (error) {
    if (error === 'cancel') return false
    throw error
  }
})

function warnBeforeUnload(event: BeforeUnloadEvent) {
  if (dirty.value) event.preventDefault()
}
onUnmounted(() => window.removeEventListener('beforeunload', warnBeforeUnload))
/** 文章切片列表（仅 published 状态加载） */
const chunks = ref<ArticleChunk[]>([])
const chunksLoading = ref(false)
const revectorizing = ref(false)

/** 是否编辑模式 */
const isEditMode = computed(() => !!route.params.id)

/** 是否可删除：仅编辑模式 + 草稿状态（与列表页一致，避免误删已发布/归档/待审核） */
const canDelete = computed(() => isEditMode.value && articleStatus.value === 'draft')

/** 是否显示切片状态区块：仅已发布文章（切片由 Worker 在发布时生成） */
const showChunks = computed(() => isEditMode.value && articleStatus.value === 'published')

/** 已发布文章正文被改动：保存后状态回到 pending，审核通过前线上仍展示上一版 */
const showRepublishNotice = computed(
  () => articleStatus.value === 'published' && content.value !== originalContent.value,
)

/** 页面标题 */
const pageTitle = computed(() => (isEditMode.value ? '编辑文章' : '创建文章'))


/** 构建创建请求体（含 department_id，对齐后端 createArticleRequest） */
function buildCreatePayload() {
 if (departmentId.value === null) {
 throw new Error('请选择科室')
 }
 return {
 title: title.value,
 content: content.value,
 summary: summary.value || undefined,
 department_id: departmentId.value,
 source: source.value || undefined,
 applicable_population: applicablePopulation.value || undefined,
 valid_until: toRFC3339(validUntil.value) || undefined,
 content_risk: contentRisk.value,
 }
}

/** 日期选择值（YYYY-MM-DD）→ RFC3339；空值返回空字符串（后端语义：清空有效期） */
function toRFC3339(date: string): string {
  if (!date) return ''
  const d = new Date(`${date}T00:00:00Z`)
  return isNaN(d.getTime()) ? '' : d.toISOString()
}

/** 构建更新请求体（不含 department_id，对齐后端 updateArticleRequest） */
function buildUpdatePayload() {
  return {
    title: title.value,
    content: content.value,
    summary: summary.value || undefined,
    source: source.value,
    applicable_population: applicablePopulation.value,
    valid_until: toRFC3339(validUntil.value),
    content_risk: contentRisk.value,
    version: articleVersion.value ?? undefined,
  }
}

/** 创建或更新文章，返回文章 ID（编辑态走更新，新建态先创建）。saveDraft/submitReview/publishDirectly 共用 */
async function ensureArticleSaved(): Promise<number> {
  if (!isEditMode.value) {
    const created = await wikiApi.createArticle(buildCreatePayload())
    // 保留创建返回的状态与版本号：审批必须携带"已审阅内容的真实版本"，缺失会被后端拒绝（P1）。
    saved.value = snapshot.value
    articleStatus.value = created.status
    articleVersion.value = created.version
    // 切换到编辑路由：提交/审批失败后重试同一篇文章（走更新），不会重复创建出待审核稿（P1）。
    // 同组件路由复用不会重新挂载，表单状态原样保留。
    await router.replace({ name: 'staff-article-edit', params: { id: String(created.id) } })
    return created.id
  }
  const articleId = Number(route.params.id)
  // 后端行为：已发布文章修改正文后状态回到 pending（审核通过前线上仍用上一版）。
  // 必须用更新返回值刷新本地状态与版本号，否则 publishDirectly 会误判为仍是 published 而跳过审核。
  const updated = await wikiApi.updateArticle(articleId, buildUpdatePayload())
  saved.value = snapshot.value
  articleStatus.value = updated.status
  articleVersion.value = updated.version
  return articleId
}

/** 存为草稿 */
async function saveDraft() {
  saving.value = true
  try {
    await ensureArticleSaved()
    router.push({ name: 'staff-articles' })
  } catch (e) {
    showFailToast(errmsg(e, '保存失败'))
  } finally {
    saving.value = false
  }
}

/** 提交审核（创建或更新后提交）。草稿/新建才真正提交；已是 pending/published 则无需重复提交 */
async function submitReview() {
  saving.value = true
  try {
    const articleId = await ensureArticleSaved()
    const st = articleStatus.value
    if (st !== 'pending' && st !== 'published') {
      await wikiApi.submitArticle(articleId)
    }
    showSuccessToast(st === 'published' ? '已保存' : (st === 'pending' ? '已在审核中' : '已提交审核'))
    router.push({ name: 'staff-articles' })
  } catch (e) {
    showFailToast(errmsg(e, '提交失败'))
  } finally {
    saving.value = false
  }
}

/** 直接发布（管理员跳过审核：draft → pending → published） */
async function publishDirectly() {
  saving.value = true
  try {
    await showConfirmDialog({
      title: '确认直接发布',
      message: `《${title.value}》将直接面向患者发布。请确认已核对全文、来源、适用人群及有效期。`,
      confirmButtonText: '确认发布',
    })
    const articleId = await ensureArticleSaved()
  const st = articleStatus.value
  // 直接发布 = 草稿/新建：先提交再审核通过；pending（含已发布改正文后回到 pending）：仅审核通过；
  // 已发布且正文未变：更新后状态仍为 published，无需再走状态机
  if (st !== 'pending' && st !== 'published') {
    await wikiApi.submitArticle(articleId)
  }
  if (st !== 'published') {
    // 审批绑定当前审阅版本：管理员在编辑页所见版本即审阅版本。
    // 提交后若版本漂移（他人编辑）后端返回 409，需刷新后重新审阅。
    const version = articleVersion.value
    if (!version) throw new Error('缺少审阅版本号，请刷新后重新审阅')
    await wikiApi.approveArticle(articleId, version)
  }
  showSuccessToast(st === 'published' ? '已保存' : '发布成功')
  router.push({ name: 'staff-articles' })
  } catch (e) {
    if (e !== 'cancel') showFailToast(errmsg(e, '发布失败'))
  } finally {
    saving.value = false
  }
}

/** 删除文章（带确认弹窗，仅草稿可删） */
async function handleDelete() {
 if (!isEditMode.value) return
 try {
 await showConfirmDialog({
 title: '确认删除',
 message: '删除后无法恢复，确定要删除这篇文章吗？',
 confirmButtonText: '删除',
 danger: true,
 cancelButtonText: '取消',
 })
 } catch (e) {
 if (e === 'cancel') return
 throw e
 }
 saving.value = true
 try {
 await wikiApi.deleteArticle(Number(route.params.id))
 saved.value = snapshot.value
 showSuccessToast('已删除')
 router.replace({ name: 'staff-articles' })
 } catch (e) {
 showFailToast(errmsg(e, '删除失败'))
 } finally {
 saving.value = false
 }
}

/** 加载切片列表（仅 published 状态调用） */
async function loadChunks() {
 if (!isEditMode.value) return
 chunksLoading.value = true
 try {
 const res = await wikiApi.listArticleChunks(Number(route.params.id))
 chunks.value = res.items
 } catch {
 // 切片加载失败不阻塞编辑，仅清空列表
 chunks.value = []
 } finally {
 chunksLoading.value = false
 }
}

/** 重新切片向量化（带确认弹窗） */
async function handleRevectorize() {
 if (!isEditMode.value) return
 try {
 await showConfirmDialog({
 title: '重新切片',
 message: '将失效当前切片并重新生成向量化切片，确认继续吗？',
 confirmButtonText: '重新切片',
 cancelButtonText: '取消',
 })
 } catch {
 return
 }
 revectorizing.value = true
 try {
 await wikiApi.revectorizeArticle(Number(route.params.id))
 showSuccessToast('已入队重新切片任务')
 // 重新加载切片（Worker 异步处理，立即刷新可能仍是旧数据，但保持 UI 一致）
 await loadChunks()
 } catch (e) {
 showFailToast(errmsg(e, '入队失败'))
 } finally {
 revectorizing.value = false
 }
}

/** 编辑模式下加载文章数据；并预加载科室列表用于下拉选择 */
onMounted(async () => {
 window.addEventListener('beforeunload', warnBeforeUnload)
 // 科室列表用于下拉选择（GET /api/base/departments 需 JWT + RequireStaff）
 loadDepartments()

 if (!isEditMode.value) {
   // 医护/科室管理员仅能在本科室创作，自动锁定主科室为默认选择
   if (!isSuperAdmin.value && ownDeptId.value !== null) {
     departmentId.value = ownDeptId.value
   }
   saved.value = snapshot.value
   return
 }
 try {
 const article = await wikiApi.getMyArticle(Number(route.params.id))
 title.value = article.title
 summary.value = stripHtml(article.summary)
 departmentId.value = article.department_id
 content.value = article.content
 source.value = article.source
 applicablePopulation.value = article.applicable_population
 // RFC3339 → 日期选择器可用的 YYYY-MM-DD（null 表示未设置）
 validUntil.value = article.valid_until ? article.valid_until.slice(0, 10) : ''
 contentRisk.value = article.content_risk
 reviewComment.value = article.review_comment
 articleStatus.value = article.status
 articleVersion.value = article.version
 originalContent.value = article.content
 editor.value?.commands.setContent(article.content)
 saved.value = snapshot.value
 // 已发布文章加载切片状态（诊断 RAG）
 if (article.status === 'published') {
 loadChunks()
 }
 } catch (e) {
 showFailToast(errmsg(e, '加载文章失败'))
 router.back()
 }
})

</script>

<template>
 <main class="staff-page">
 <!-- 动作统一收敛到底部操作行（存为草稿/提交审核/直接发布），顶栏不再放保存按钮 -->
 <AppHeader :title="pageTitle" @back="router.back" />

 <!-- 表单字段 -->
 <section :inert="saving || (isEditMode && !articleVersion)" class="flex flex-col gap-[var(--spacer-20)] px-[var(--spacer-16)] py-[var(--spacer-16)]">
 <p v-if="articleStatus === 'draft' && reviewComment" class="staff-summary wrap-anywhere">退回意见 · {{ reviewComment }}</p>
 <!-- 文章标题 -->
 <div class="flex flex-col gap-[var(--spacer-8)]">
 <label class="font-heading text-body-base font-medium text-text">
 文章标题<span class="text-[var(--status-error-default)]">*</span>
 </label>
 <div class="ds-field-wrap">
 <input
 v-model="title"
 type="text"
 placeholder="请输入文章标题"
 >
 </div>
 </div>

 <!-- 科室选择 -->
 <button v-if="departmentError" type="button" class="staff-link" @click="loadDepartments">
  科室加载失败，点击重试
 </button>
 <div class="flex flex-col gap-[var(--spacer-8)]">
 <label class="font-heading text-body-base font-medium text-text">
 科室选择<span class="text-[var(--status-error-default)]">*</span>
 </label>
 <div class="relative">
 <select
 v-model="departmentId"
 class="ds-select"
 :disabled="!isSuperAdmin"
 >
 <option :value="null" disabled>请选择科室</option>
 <option v-for="opt in allowedDepartments" :key="String(opt.id)" :value="opt.id">
 {{ opt.label }}
 </option>
 </select>
 <ChevronDown class="pointer-events-none absolute right-[var(--spacer-12)] top-1/2 h-4 w-4 -translate-y-1/2 text-icon-tertiary" />
 </div>
 </div>

 <!-- 摘要 -->
 <div class="flex flex-col gap-[var(--spacer-8)]">
 <label class="font-heading text-body-base font-medium text-text">
 摘要
 </label>
 <textarea
 v-model="summary"
 rows="3"
 placeholder="请输入文章摘要..."
 class="ds-textarea"
 />
 </div>

 <!-- 正文内容（TipTap 富文本编辑器） -->
 <div class="flex flex-col gap-[var(--spacer-8)]">
 <label class="font-heading text-body-base font-medium text-text">
 正文内容
 </label>
 <div
 class="overflow-hidden rounded-[var(--ds-control-radius-md)] border border-[var(--border-neutral-l1)] bg-[var(--bg-base-default)]"
 >
 <ArticleEditorToolbar :editor="editor" :uploading="uploading" @pick-image="pickImage" />
 <!-- 隐藏的图片选择框（仅接受图片，上传结果插入为 <img>，不参与向量化） -->
 <input
 ref="fileInput"
 type="file"
 accept="image/jpeg,image/png,image/webp,image/gif"
 class="hidden"
 aria-hidden="true"
 @change="onImageSelected"
 >
 <!-- 编辑区 -->
 <EditorContent
 class="prose-article min-h-[180px] px-[var(--spacer-12)] py-[var(--spacer-12)] font-heading text-body-base text-text"
 :editor="editor"
 />
 </div>
 </div>

 <!-- 知识元数据（创建/编辑均可设置：决定复审周期与检索可见性） -->
 <ArticleMetaFields
 v-model:source="source"
 v-model:applicable-population="applicablePopulation"
 v-model:valid-until="validUntil"
 v-model:content-risk="contentRisk"
 />

 <!-- 切片状态（仅已发布文章显示，契约 §4.12/4.13） -->
 <ArticleChunksPanel
 v-if="showChunks"
 :chunks="chunks"
 :loading="chunksLoading"
 :revectorizing="revectorizing"
 @revectorize="handleRevectorize"
 />
 </section>

 <!-- 底部固定操作栏 -->
 <div
 class="fixed inset-x-0 bottom-0 z-40 border-t border-[var(--border-neutral-l1)] bg-[var(--bg-base-default)] pb-[env(safe-area-inset-bottom,0px)]"
 >
 <!-- 已发布文章正文改动提示：保存后回到待审核，审核通过前线上仍展示上一版 -->
 <p
 v-if="showRepublishNotice"
 class="mx-auto max-w-[480px] px-[var(--spacer-16)] pt-[var(--spacer-8)] font-heading text-body-xs text-[var(--status-warning-default)]"
 >
 已发布文章修改正文后需重新审核，审核通过前线上仍展示上一版本
 </p>
 <div class="mx-auto flex max-w-[480px] gap-[var(--spacer-12)] px-[var(--spacer-16)] py-[var(--spacer-12)]">
 <button
 v-if="canDelete"
 type="button"
 class="ds-icon-btn ds-icon-btn--sm ds-icon-btn--danger shrink-0"
 :disabled="saving || uploading || (isEditMode && !articleVersion)"
 aria-label="删除"
 @click="handleDelete"
 >
 <Trash2 class="icon h-4 w-4" />
 </button>
 <button
 type="button"
 class="min-h-[var(--touch-target-min)] flex-1 rounded-[var(--ds-control-radius-md)] border border-[var(--border-neutral-l1)] bg-[var(--bg-overlay-l1)] font-heading text-body-base font-medium text-text transition-colors hover:bg-[var(--bg-overlay-l2)] disabled:opacity-50"
 :disabled="saving || uploading || (isEditMode && !articleVersion)"
 @click="saveDraft"
 >
 {{ isEditMode ? '保存修改' : '存为草稿' }}
 </button>
 <button
 v-if="!isAdmin"
 type="button"
 class="min-h-[var(--touch-target-min)] flex-1 rounded-[var(--ds-control-radius-md)] border border-transparent bg-[var(--bg-brand)] font-heading text-body-base font-medium text-white transition-colors hover:bg-[var(--bg-brand-hover)] disabled:opacity-50"
 :disabled="saving || uploading || (isEditMode && !articleVersion)"
 @click="submitReview"
 >
 提交审核
 </button>
 <button
 v-if="isAdmin"
 type="button"
 class="min-h-[var(--touch-target-min)] flex-1 rounded-[var(--ds-control-radius-md)] border border-transparent bg-[var(--bg-brand)] font-heading text-body-base font-medium text-white transition-colors hover:bg-[var(--bg-brand-hover)] disabled:opacity-50"
 :disabled="saving || uploading || (isEditMode && !articleVersion)"
 @click="publishDirectly"
 >
 直接发布
 </button>
 </div>
 </div>
 </main>
</template>
