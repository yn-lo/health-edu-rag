<script setup lang="ts">
/**
 * 医护端文章编辑/创建表单
 * 标题 + 科室选择 + 摘要 + TipTap 富文本编辑器 + 底部操作栏
 * API: wikiApi.createArticle() + wikiApi.updateArticle() + wikiApi.submitArticle()
 */
import { ref, computed, onMounted, onUnmounted, useTemplateRef } from 'vue'
import { onBeforeRouteLeave, useRouter, useRoute } from 'vue-router'
import { Building2, ChevronDown, Trash2, FileText, BookMarked } from '@lucide/vue'
import { EditorContent, isNodeEmpty } from '@tiptap/vue-3'
import { useDsToast, useDsDialog } from '@/shared/composables'
import { usePageBack } from '@/shared/composables/usePageBack'
import { AppHeader } from '@/shared/components'
import { wikiApi, useDepartmentOptions, stripHtml } from '@/shared'
import { errmsg } from '@/shared/api/client'
import { useAuthStore } from '@/stores/auth'
import { ADMIN_ROLES, SUPER_ADMIN_ROLE } from '@/shared/constants/roles'
import { CONTENT_RISK_DEFAULT } from '@/shared/constants/wiki'
import { useArticleEditor } from '@/staff/composables/useArticleEditor'
import ArticleEditorToolbar from '@/staff/components/ArticleEditorToolbar.vue'
import ArticleContent from '@/shared/components/ArticleContent.vue'
import ArticleMetaFields from '@/staff/components/ArticleMetaFields.vue'
import type { ArticleStaff, ContentRisk } from '@/shared'

const router = useRouter()
const route = useRoute()
const { goBack } = usePageBack('/staff/articles')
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
const titleInput = useTemplateRef<HTMLInputElement>('titleInput')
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
const allowReference = ref(false)
const saving = ref(false)
const { options: departmentOptions, load: loadDepartments, error: departmentError } = useDepartmentOptions()
const originalArticle = ref<ArticleStaff>()
const articleStatus = computed(() => originalArticle.value?.status)
const articleVersion = computed(() => originalArticle.value?.version)
const snapshot = computed(() => JSON.stringify([
  title.value, departmentId.value, summary.value, content.value, source.value,
  applicablePopulation.value, validUntil.value, contentRisk.value, allowReference.value,
]))
const saved = ref(snapshot.value)
const dirty = computed(() => saved.value !== snapshot.value)

let deleted = false
onBeforeRouteLeave(async to => {
  // 从详情进入编辑后删除，返回时用原筛选列表替换失效的详情记录。
  if (deleted && to.name === 'staff-article-detail') {
    return { name: 'staff-articles', query: to.query, replace: true }
  }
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

/** 是否编辑模式 */
const isEditMode = computed(() => !!route.params.id)

/** 是否可删除：仅编辑模式 + 草稿状态（与列表页一致，避免误删已发布/归档/待审核） */
const canDelete = computed(() => isEditMode.value && articleStatus.value === 'draft')

/** 患者可见字段或风险等级修改后，服务端要求重新审核。 */
const showRepublishNotice = computed(() => {
  const article = originalArticle.value
  return article?.status === 'published' && (
    title.value !== article.title || summary.value !== stripHtml(article.summary) ||
    content.value !== article.content || applicablePopulation.value !== article.applicable_population ||
    validUntil.value !== (article.valid_until?.slice(0, 10) ?? '') || contentRisk.value !== article.content_risk
  )
})

/** 页面标题 */
const pageTitle = computed(() => (isEditMode.value ? '编辑文章' : '创建文章'))

const previewing = computed(() => route.query.preview === '1')
const SUMMARY_MAX_CHARS = 100
const ARTICLE_FIELD_MAX_CHARS = 255

// 对齐服务端保存规则：新稿或正文变更时，未填摘要会自动截取纯文本前 100 字。
const previewArticle = computed(() => {
  const autoSummary = content.value !== originalArticle.value?.content
  const raw = summary.value || (autoSummary ? content.value : '')
  const text = new DOMParser().parseFromString(stripHtml(raw), 'text/html').body.textContent
  const department = allowedDepartments.value.find(option => option.id === departmentId.value)
  return {
    ...originalArticle.value,
    title: title.value || '未填写标题',
    content: content.value,
    summary: Array.from(text).slice(0, SUMMARY_MAX_CHARS).join(''),
    applicable_population: applicablePopulation.value,
    department_name: department?.label.replace(/^\s+└ /, '') ?? originalArticle.value?.department_name,
    author_name: originalArticle.value?.author_name ?? authStore.user?.username,
  }
})

function preview() {
  router.push({ query: { ...route.query, preview: '1' } })
}

function validateArticle() {
  if (!title.value.trim()) {
    showFailToast('请输入文章标题')
    titleInput.value!.focus()
    return false
  }
  for (const [label, value] of Object.entries({ 文章标题: title.value, 知识来源: source.value, 适用人群: applicablePopulation.value })) {
    if (Array.from(value).length > ARTICLE_FIELD_MAX_CHARS) {
      showFailToast(`${label}不能超过 ${ARTICLE_FIELD_MAX_CHARS} 字`)
      return false
    }
  }
  if (isNodeEmpty(editor.value!.state.doc, { ignoreWhitespace: true })) {
    showFailToast('请输入文章正文')
    editor.value!.commands.focus()
    return false
  }
  return true
}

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
 allow_reference: allowReference.value,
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
    summary: summary.value,
    allow_reference: allowReference.value,
    source: source.value,
    applicable_population: applicablePopulation.value,
    valid_until: toRFC3339(validUntil.value),
    content_risk: contentRisk.value,
    version: articleVersion.value,
  }
}

/** 创建或更新文章，返回文章 ID（编辑态走更新，新建态先创建）。saveDraft/submitReview/publishDirectly 共用 */
async function ensureArticleSaved(): Promise<number> {
  if (!isEditMode.value) {
    const created = await wikiApi.createArticle(buildCreatePayload())
    // 保留创建返回的状态与版本号：审批必须携带"已审阅内容的真实版本"，缺失会被后端拒绝（P1）。
    originalArticle.value = created
    saved.value = snapshot.value
    // 切换到编辑路由：提交/审批失败后重试同一篇文章（走更新），不会重复创建出待审核稿（P1）。
    // 同组件路由复用不会重新挂载，表单状态原样保留。
    await router.replace({ name: 'staff-article-edit', params: { id: String(created.id) } })
    return created.id
  }
  const articleId = Number(route.params.id)
  // 后端行为：已发布文章修改正文后状态回到 pending（审核通过前线上仍用上一版）。
  // 必须用更新返回值刷新本地状态与版本号，否则 publishDirectly 会误判为仍是 published 而跳过审核。
  originalArticle.value = await wikiApi.updateArticle(articleId, buildUpdatePayload())
  saved.value = snapshot.value
  return articleId
}

/** 存为草稿 */
async function saveDraft() {
  if (!validateArticle()) return
  saving.value = true
  try {
    await ensureArticleSaved()
    router.replace({ name: 'staff-articles' })
  } catch (e) {
    showFailToast(errmsg(e, '保存失败'))
  } finally {
    saving.value = false
  }
}

/** 提交审核（创建或更新后提交）。草稿/新建才真正提交；已是 pending/published 则无需重复提交 */
async function submitReview() {
  if (!validateArticle()) return
  saving.value = true
  try {
    const articleId = await ensureArticleSaved()
    const st = articleStatus.value
    if (st !== 'pending' && st !== 'published') {
      await wikiApi.submitArticle(articleId)
    }
    showSuccessToast(st === 'published' ? '已保存' : (st === 'pending' ? '已在审核中' : '已提交审核'))
    router.replace({ name: 'staff-articles' })
  } catch (e) {
    showFailToast(errmsg(e, '提交失败'))
  } finally {
    saving.value = false
  }
}

/** 直接发布（管理员跳过审核：draft → pending → published） */
async function publishDirectly() {
  if (!validateArticle()) return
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
  router.replace({ name: 'staff-articles' })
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
 deleted = true
 saved.value = snapshot.value
 showSuccessToast('已删除')
 goBack()
 } catch (e) {
 showFailToast(errmsg(e, '删除失败'))
 } finally {
 saving.value = false
 }
}

/** 编辑模式下加载文章数据；并预加载科室列表用于下拉选择 */
onMounted(async () => {
 window.addEventListener('beforeunload', warnBeforeUnload)
 // 预览只对应当前表单的内存状态，刷新或直接打开链接时回到表单。
 if (previewing.value) await router.replace({ query: { ...route.query, preview: undefined } })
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
 if (article.status === 'archived') {
   await router.replace({ name: 'staff-article-detail', params: { id: article.id } })
   return
 }
 originalArticle.value = article
 title.value = article.title
 summary.value = stripHtml(article.summary)
 departmentId.value = article.department_id
 content.value = article.content
 source.value = article.source
 applicablePopulation.value = article.applicable_population
 // RFC3339 → 日期选择器可用的 YYYY-MM-DD（null 表示未设置）
 validUntil.value = article.valid_until ? article.valid_until.slice(0, 10) : ''
 contentRisk.value = article.content_risk
 allowReference.value = article.allow_reference
 editor.value?.commands.setContent(article.content, { emitUpdate: false })
 saved.value = snapshot.value
 } catch (e) {
 showFailToast(errmsg(e, '加载文章失败'))
 goBack()
 }
})

</script>

<template>
  <main v-if="previewing" class="staff-page staff-reading">
    <AppHeader title="患者视角预览" @back="router.back">
      <template #right><button class="staff-link" @click="router.back()">继续编辑</button></template>
    </AppHeader>
    <ArticleContent :article="previewArticle" />
  </main>
  <main v-show="!previewing" class="staff-page">
    <AppHeader :title="pageTitle" @back="goBack">
      <template #right>
        <span v-if="articleVersion" class="ds-tag ds-tag--primary">版本 {{ articleVersion }}</span>
        <button class="staff-link px-2" :disabled="saving || uploading || (isEditMode && !articleVersion)" @click="preview">预览</button>
      </template>
    </AppHeader>
    <div :inert="saving || (isEditMode && !articleVersion)" class="staff-content">
      <p v-if="articleStatus === 'draft' && originalArticle?.review_comment" class="staff-notice mb-3">退回意见 · {{ originalArticle.review_comment }}</p>
      <section class="staff-panel staff-compose">
        <input ref="titleInput" v-model="title" class="staff-compose-title" type="text" aria-label="文章标题" aria-required="true" placeholder="请输入文章标题">
        <button v-if="departmentError" class="staff-link" @click="loadDepartments">科室加载失败，点击重试</button>
        <label class="staff-article-dept">
          <Building2 :size="18" />
          <span>所属科室</span>
          <select v-model="departmentId" class="ds-select" aria-label="所属科室" :disabled="!isSuperAdmin || isEditMode">
            <option :value="null" disabled>请选择科室</option>
            <option v-for="opt in allowedDepartments" :key="String(opt.id)" :value="opt.id">{{ opt.label }}</option>
          </select>
          <ChevronDown v-if="isSuperAdmin && !isEditMode" :size="17" />
        </label>
        <label>
          <span class="staff-field-label">摘要 <small>选填</small></span>
          <textarea v-model="summary" rows="2" placeholder="请输入文章摘要..." class="ds-textarea" />
        </label>
      </section>
      <section>
        <h2 class="staff-group-title"><FileText :size="18" />正文内容</h2>
        <div class="staff-panel staff-writing">
          <ArticleEditorToolbar :editor="editor" :uploading="uploading" @pick-image="pickImage" />
          <input ref="fileInput" type="file" accept="image/jpeg,image/png,image/webp,image/gif" class="hidden" aria-hidden="true" @change="onImageSelected">
          <EditorContent class="prose-article" :editor="editor" />
        </div>
      </section>
      <section>
        <h2 class="staff-group-title"><BookMarked :size="18" />来源与适用范围</h2>
        <ArticleMetaFields
          v-model:source="source" v-model:applicable-population="applicablePopulation"
          v-model:valid-until="validUntil" v-model:content-risk="contentRisk"
          v-model:allow-reference="allowReference"
        />
      </section>
    </div>
    <footer class="staff-save staff-compose-actions">
      <p v-if="showRepublishNotice" class="staff-warning">修改后需重新审核，审核通过前仍展示上一版本。</p>
      <fieldset :disabled="saving || uploading || (isEditMode && !articleVersion)" class="staff-actions">
        <button v-if="canDelete" class="staff-link staff-urgent" aria-label="删除" @click="handleDelete"><Trash2 :size="19" /></button>
        <button class="ds-btn ds-btn--secondary" @click="saveDraft">{{ isEditMode ? '保存修改' : '存为草稿' }}</button>
        <button v-if="!isAdmin" class="ds-btn ds-btn--primary" @click="submitReview">提交审核</button>
        <button v-else class="ds-btn ds-btn--primary" @click="publishDirectly">直接发布</button>
      </fieldset>
    </footer>
  </main>
</template>
