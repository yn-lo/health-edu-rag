<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { AppHeader } from '@/shared/components'
import { useDsDialog, useDsToast, usePagedList } from '@/shared/composables'
import { fmtDateTime, staffChatApi } from '@/shared'
import { errmsg } from '@/shared/api/client'
import type { CrisisEventItem, CrisisLevel } from '@/shared'
import StaffQueue from '@/staff/components/StaffQueue.vue'

const router = useRouter()
const { showSuccessToast, showFailToast } = useDsToast()
const { showConfirmDialog } = useDsDialog()
const levels = { high: '高风险', medium: '中风险', low: '低风险' }
const level = ref<CrisisLevel | ''>('')
const status = ref('pending')
const search = ref('')
const appliedSearch = ref('')
const notes = ref<Record<number, string>>({})
const saving = ref(false)
const { items, page, pageSize, total, loading, failed, load, onFilterChange } = usePagedList({
  pageSize: 20,
  fetcher: params => staffChatApi.listCrisisEvents({
    ...params,
    handled: status.value === 'all' ? undefined : status.value === 'handled',
    level: level.value || undefined,
    search: appliedSearch.value || undefined,
  }),
})

function filter() {
  appliedSearch.value = search.value.trim()
  void onFilterChange()
}

function changePage(next: number) {
  page.value = next
  void load()
  window.scrollTo(0, 0)
}

async function handle(event: CrisisEventItem) {
  const note = notes.value[event.id]?.trim()
  if (!note || saving.value) return
  saving.value = true
  try {
    await showConfirmDialog({
      title: '确认处理完成',
      message: `将 ${event.patient_name} 的事件 #${event.id} 标记为已处理，并保存处理记录。`,
      confirmButtonText: '确认完成',
    })
    await staffChatApi.handleCrisisEvent(event.id, { note })
    delete notes.value[event.id]
    showSuccessToast('处理记录已保存')
    await load()
  } catch (e) {
    if (e !== 'cancel') showFailToast(errmsg(e, '处理失败，请核对事件状态'))
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>

<template>
  <main>
    <AppHeader title="危机事件" @back="router.back" />
    <div class="staff-content">
      <form role="search" @submit.prevent="filter">
        <div class="flex gap-2">
          <input v-model="search" type="search" class="staff-field min-w-0" placeholder="搜索患者名或触发内容" aria-label="搜索患者名或触发内容" @input="!search && appliedSearch && filter()">
          <button class="ds-btn ds-btn--primary shrink-0">搜索</button>
        </div>
        <div class="staff-filters">
          <select v-model="status" aria-label="处理状态" class="staff-field" @change="filter">
            <option value="pending">未处理</option>
            <option value="handled">已处理</option>
            <option value="all">全部状态</option>
          </select>
          <select v-model="level" aria-label="风险级别" class="staff-field" @change="filter">
            <option value="">全部级别</option>
            <option v-for="(label, key) in levels" :key="key" :value="key">{{ label }}</option>
          </select>
        </div>
      </form>
      <span v-if="appliedSearch" class="staff-meta">搜索结果「{{ appliedSearch }}」</span>
      <StaffQueue v-bind="{ page, pageSize, total, loading, failed }" empty="没有符合条件的危机事件" @retry="load" @change="changePage">
        <article v-for="event in items" :key="event.id" class="staff-record staff-panel">
          <div class="staff-line">
            <strong :class="{ 'staff-urgent': event.level === 'high' }">{{ levels[event.level] }} · {{ event.handled ? '已处理' : '未处理' }}</strong>
            <time>{{ fmtDateTime(event.created_at) }}</time>
          </div>
          <h3>{{ event.patient_name }} · #{{ event.id }}</h3>
          <p>{{ event.triggered_content }}</p>
          <span v-if="event.matched_keywords?.length" class="staff-meta">命中词 {{ event.matched_keywords.join('、') }}</span>
          <span v-if="event.escalated_at" class="staff-warning">已升级 {{ fmtDateTime(event.escalated_at) }}</span>
          <template v-if="!event.handled">
            <p v-if="event.acknowledge_overdue" class="staff-urgent">已超时未处理</p>
            <span v-if="event.acknowledge_due_at" class="staff-meta">响应时限 {{ fmtDateTime(event.acknowledge_due_at) }}</span>
            <textarea v-model="notes[event.id]" class="staff-field" :disabled="saving" rows="2" aria-label="处理记录" placeholder="填写已采取的措施和处理结果" />
            <div class="staff-actions">
              <button class="ds-btn ds-btn--primary" :disabled="saving || !notes[event.id]?.trim()" @click="handle(event)">记录并标记已处理</button>
            </div>
          </template>
          <template v-else>
            <span v-if="event.handled_at" class="staff-meta">处理时间 {{ fmtDateTime(event.handled_at) }}</span>
            <p>处理记录 {{ event.handle_note || '未填写' }}</p>
          </template>
        </article>
      </StaffQueue>
    </div>
  </main>
</template>
