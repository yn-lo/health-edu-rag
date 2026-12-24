<script setup lang="ts">
/**
 * FeedbackStats 反馈统计 — 医护端
 * 数据源: GET /api/staff/chat/feedback/stats（三态汇总 + 最近反馈）
 * 反馈三态由患者端在 AI 回答上提交（解决了/部分解决/未解决）
 */
import { ref, computed, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { CheckCircle2, CircleDot, CircleX } from '@lucide/vue'
import { useDsToast } from '@/shared/composables'
import { AppHeader, PageShell, EmptyState } from '@/shared/components'
import { staffChatApi, fmtDateTime } from '@/shared'
import { errmsg } from '@/shared/api/client'
import { feedbackLabel } from '@/shared/constants/feedback'
import type { FeedbackStatsItem, MessageFeedbackValue } from '@/shared'

const router = useRouter()
const { showFailToast } = useDsToast()

const loading = ref(true)
const failed = ref(false)
const stats = ref<{ total: number; solved: number; partial: number; unsolved: number }>({
  total: 0,
  solved: 0,
  partial: 0,
  unsolved: 0,
})
const recent = ref<FeedbackStatsItem[]>([])

/** 解决率（已解决 / 全部反馈，无反馈时显示 --） */
const resolveRate = computed(() =>
  stats.value.total > 0 ? Math.round((stats.value.solved / stats.value.total) * 100) : null,
)

/** 反馈值 → ds-tag 变体 */
function tagType(value: MessageFeedbackValue): 'success' | 'warning' | 'danger' {
  if (value === 'solved') return 'success'
  if (value === 'partial') return 'warning'
  return 'danger'
}

async function loadStats() {
  failed.value = false
  loading.value = true
  try {
    const res = await staffChatApi.getFeedbackStats()
    stats.value = { total: res.total, solved: res.solved, partial: res.partial, unsolved: res.unsolved }
    recent.value = res.recent
  } catch (e) {
    failed.value = true
    showFailToast(errmsg(e, '加载失败'))
  } finally {
    loading.value = false
  }
}

onMounted(loadStats)
</script>

<template>
  <PageShell :bottom-nav="false">
    <AppHeader title="反馈统计" @back="router.back" />

    <div v-if="loading" class="staff-state">正在加载…</div>
    <div v-else-if="failed" class="staff-state" role="alert">
      反馈统计加载失败
      <button class="ds-btn ds-btn--secondary" @click="loadStats">重新加载</button>
    </div>
    <div v-else class="staff-content">
      <h2>患者反馈 · {{ stats.total }} 条</h2>
      <div class="staff-panel staff-record">
        <div class="staff-line">
          <span>解决率</span>
          <strong>{{ resolveRate === null ? '暂无数据' : resolveRate + '%' }}</strong>
        </div>
        <div class="staff-line mt-4">
          <span>已解决 {{ stats.solved }}</span>
          <span>部分解决 {{ stats.partial }}</span>
          <span>未解决 {{ stats.unsolved }}</span>
        </div>
      </div>
      <h2>最近反馈</h2>
      <EmptyState v-if="recent.length === 0" text="暂无患者反馈" />
      <div v-else class="ds-list rounded-[var(--radius-card-large)] bg-[var(--bg-base-default)] overflow-hidden">
        <article
          v-for="item in recent"
          :key="item.message_id"
          class="ds-list-item ds-list-item--divider"
        >
          <span
            class="ds-list-item__icon"
            :class="item.feedback === 'solved'
              ? 'ds-list-item__icon--success'
              : item.feedback === 'partial'
                ? 'ds-list-item__icon--alert'
                : 'ds-list-item__icon--error'"
          >
            <CircleDot v-if="item.feedback === 'partial'" :size="20" />
            <CircleX v-else-if="item.feedback === 'unsolved'" :size="20" />
            <CheckCircle2 v-else :size="20" />
          </span>
          <div class="ds-list-item__content">
            <span class="ds-list-item__title">{{ item.content }}</span>
            <span class="ds-list-item__meta flex-wrap">
              <span class="ds-tag ds-tag--plain" :class="'ds-tag--' + tagType(item.feedback)">
                {{ feedbackLabel(item.feedback) }}
              </span>
              <span>· {{ fmtDateTime(item.created_at) }}</span>
            </span>
          </div>
        </article>
      </div>
    </div>
  </PageShell>
</template>
