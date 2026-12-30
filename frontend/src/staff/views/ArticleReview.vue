<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { usePageBack } from '@/shared/composables/usePageBack'
import { ChevronRight, FileClock, ShieldAlert } from '@lucide/vue'
import { useDsToast, useDsDialog, usePagedList } from '@/shared/composables'
import { AppHeader } from '@/shared/components'
import { wikiApi, fmtShortDate, type ArticleStaff } from '@/shared'
import { errmsg } from '@/shared/api/client'
import ArticleReader from '@/staff/components/ArticleReader.vue'
import StaffQueue from '@/staff/components/StaffQueue.vue'

const { goBack } = usePageBack('/staff/articles')
const { showSuccessToast, showFailToast } = useDsToast()
const { showConfirmDialog } = useDsDialog()
const legacyReviewCount = ref(0)
const { items, page, pageSize, total, loading, failed, load } = usePagedList({
  pageSize: 20,
  fetcher: async params => {
    const result = await wikiApi.listMyArticles({ ...params, status: 'pending' })
    legacyReviewCount.value = result.legacy_review_count
    return result
  },
})
const draft = ref<ArticleStaff>()
const busy = ref(false)
const rejecting = ref(false)
const reason = ref('')

function changePage(next: number) {
  page.value = next
  void load()
}

function back() {
  if (busy.value) return
  if (!draft.value) return goBack()
  draft.value = undefined
  rejecting.value = false
  reason.value = ''
  window.scrollTo(0, 0)
}

async function review(article: ArticleStaff) {
  busy.value = true
  try {
    const current = await wikiApi.getMyArticle(article.id)
    if (current.status !== 'pending' || current.version !== article.version) {
      showFailToast('文章已变更，请重新选择')
      await load()
      return
    }
    draft.value = current
    window.scrollTo(0, 0)
  } catch (e) {
    showFailToast(errmsg(e, '无法获取待审正文'))
  } finally {
    busy.value = false
  }
}

async function decide() {
  const article = draft.value
  const reject = rejecting.value
  if (!article || busy.value || (reject && !reason.value.trim())) return
  busy.value = true
  try {
    await showConfirmDialog({
      title: reject ? '退回作者修改' : '确认审核并发布',
      message: `《${article.title}》版本 ${article.version}。` + (reject ? reason.value.trim() : '请确认正文、资料来源和适用人群已核对。'),
      confirmButtonText: reject ? '确认退回' : '通过并发布',
    })
    if (reject) {
      await wikiApi.rejectArticle(article.id, article.version, reason.value.trim())
    } else {
      await wikiApi.approveArticle(article.id, article.version)
    }
    showSuccessToast(reject ? '已退回作者' : '已发布')
  } catch (e) {
    if (e === 'cancel') return
    showFailToast(errmsg(e, '操作失败，请重新核对文章状态'))
    if ((e as { response?: { status: number } })?.response?.status !== 409) return
  } finally {
    busy.value = false
  }
  back()
  await load()
}

onMounted(load)
</script>

<template>
  <main class="staff-page">
    <AppHeader :title="draft ? '审阅正文' : '文章审核'" @back="back" />
    <div :class="{ 'staff-content': !draft }">
      <template v-if="draft">
        <ArticleReader :article="draft" />
        <footer class="staff-save staff-compose-actions">
          <textarea v-if="rejecting" v-model="reason" class="staff-field" rows="3" placeholder="填写退回原因和修改建议" aria-label="退回原因" :disabled="busy" />
          <div class="staff-actions">
            <button class="ds-btn ds-btn--secondary" :disabled="busy" @click="rejecting = !rejecting">{{ rejecting ? '取消退回' : '退回修改' }}</button>
            <button class="ds-btn ds-btn--primary" :disabled="busy || (rejecting && !reason.trim())" @click="decide">{{ rejecting ? '确认退回' : '通过并发布' }}</button>
          </div>
        </footer>
      </template>
      <StaffQueue v-else v-bind="{ page, pageSize, total, loading, failed }" empty="暂无待审核文章" @retry="load" @change="changePage">
        <p v-if="legacyReviewCount" class="staff-notice mb-3">含历史复审 {{ legacyReviewCount }} 篇。请核对适用人群和正文，确认无误后可直接发布。</p>
        <div class="staff-panel">
          <button v-for="article in items" :key="article.id" class="staff-row" :disabled="busy" @click="review(article)">
            <span class="staff-icon" :class="{ amber: article.content_risk === 'high' }">
              <ShieldAlert v-if="article.content_risk === 'high'" :size="19" />
              <FileClock v-else :size="19" />
            </span>
            <span class="grow">
              <span v-if="article.needs_legacy_review" class="ds-tag ds-tag--primary mr-1">历史复审</span>
              <span v-if="article.content_risk === 'high'" class="ds-tag ds-tag--warning mr-1">高风险</span>{{ article.title }}
              <small>{{ article.department_name }} · {{ article.author_name }} · {{ fmtShortDate(article.updated_at) }}</small>
            </span>
            <ChevronRight :size="18" />
          </button>
        </div>
      </StaffQueue>
    </div>
  </main>
</template>
