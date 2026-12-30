<script setup lang="ts">
import StaffPager from '@/staff/components/StaffPager.vue'
/**
 * 邀请码管理 — 管理员生成患者注册邀请码 + 列表查看
 * API: authApi.createInviteCodes / authApi.listInviteCodes
 * 生成：6 位纯数字、有效期 30 天、一次性；PATIENT 注册强制必填。
 */
import { ref, computed, onMounted } from 'vue'
import { usePageBack } from '@/shared/composables/usePageBack'
import { Ticket, Copy, Plus, Minus } from '@lucide/vue'
import { AppHeader } from '@/shared/components'
import { useDsToast } from '@/shared/composables'
import { authApi, errmsg, usePagedList } from '@/shared'
import type { InviteCode } from '@/shared'

const { goBack } = usePageBack('/staff/profile/config')
const { showSuccessToast, showFailToast } = useDsToast()

// 分页列表（含已用/已过期）
const { items: codes, loading, failed, page, pageSize, total, load } = usePagedList<InviteCode>({
  pageSize: 50,
  fetcher: (params) => authApi.listInviteCodes(params),
})

// 生成表单
const MAX_COUNT = 100
const count = ref(1)
const validCount = computed(() => Number.isInteger(count.value) && count.value >= 1 && count.value <= MAX_COUNT)
const generating = ref(false)
// 本次生成的新码（蓝色高亮提示，含复制）
const newCodes = ref<InviteCode[]>([])

async function generate() {
  generating.value = true
  try {
    const created = await authApi.createInviteCodes(count.value)
    newCodes.value = created
    showSuccessToast(`已生成 ${created.length} 个邀请码`)
    page.value = 1
    await load()
  } catch (e) {
    showFailToast(errmsg(e, '生成失败'))
  } finally {
    generating.value = false
  }
}

function statusOf(c: InviteCode) {
  if (c.used_at) return { text: '已使用', cls: 'ds-tag--default ds-tag--plain' }
  if (new Date(c.expires_at).getTime() <= Date.now()) return { text: '已过期', cls: 'ds-tag--danger ds-tag--plain' }
  return { text: '未使用', cls: 'ds-tag--success ds-tag--plain' }
}

async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    showSuccessToast('已复制')
  } catch {
    showFailToast('复制失败，请手动选择复制')
  }
}

const stat = computed(() => {
  const total = codes.value.length
  const unused = codes.value.filter((c) => !c.used_at && new Date(c.expires_at).getTime() > Date.now()).length
  return [
    { value: String(total), label: '本页' },
    { value: String(unused), label: '可用' },
  ]
})

onMounted(() => load())
</script>

<template>
  <main class="staff-page">
    <AppHeader title="邀请码管理" @back="goBack" />
    <div class="staff-content">
      <section class="staff-panel staff-ticket">
        <div class="staff-feature">
          <span class="staff-icon mint"><Ticket /></span>
          <div>
            <h2>患者注册邀请码</h2>
            <p>30 天内有效，每个邀请码仅可使用一次</p>
          </div>
        </div>
        <div class="staff-issue">
          <div class="staff-stepper">
            <button aria-label="减少数量" :disabled="count <= 1 || generating" @click="count--"><Minus :size="17" /></button>
            <input v-model.number="count" aria-label="生成数量" :aria-invalid="!validCount" aria-describedby="count-hint" type="number" inputmode="numeric" min="1" :max="MAX_COUNT" :disabled="generating">
            <button aria-label="增加数量" :disabled="count >= MAX_COUNT || generating" @click="count++"><Plus :size="17" /></button>
          </div>
          <button class="ds-btn ds-btn--primary" :disabled="generating || !validCount" @click="generate">{{ generating ? '生成中…' : '生成邀请码' }}</button>
        </div>
        <p id="count-hint" class="staff-meta">
          <template v-if="validCount">每次可生成 1–{{ MAX_COUNT }} 个</template>
          <span v-else class="ds-field-error">请输入 1–{{ MAX_COUNT }} 之间的整数</span>
        </p>
      </section>
      <section v-if="newCodes.length" aria-live="polite">
        <h2>本次生成 · {{ newCodes.length }} 个</h2>
        <div class="staff-fresh">
          <button v-for="item in newCodes" :key="item.code" class="staff-link" @click="copy(item.code)">{{ item.code }} <Copy :size="15" /></button>
        </div>
      </section>
      <section :aria-busy="loading">
        <div class="staff-line mb-3">
          <h2>全部邀请码</h2>
          <div v-if="!loading && !failed" class="flex gap-3"><span v-for="s in stat" :key="s.label">{{ s.label }} {{ s.value }}</span></div>
        </div>
        <div v-if="loading" class="staff-state">加载中…</div>
        <button v-else-if="failed" class="staff-link" @click="load">加载失败，点击重试</button>
        <div v-else-if="!codes.length" class="staff-panel staff-state">暂无邀请码</div>
        <div v-else class="staff-panel">
          <article v-for="item in codes" :key="item.id" class="staff-row">
            <div class="grow">
              <div class="flex flex-wrap items-center gap-3">
                <strong class="staff-digits">{{ item.code }}</strong>
                <span class="ds-tag" :class="statusOf(item).cls">{{ statusOf(item).text }}</span>
              </div>
              <small>过期时间 {{ new Date(item.expires_at).toLocaleDateString() }}</small>
              <small v-if="item.used_at">使用时间 {{ new Date(item.used_at).toLocaleString() }}</small>
            </div>
            <button class="staff-copy" :aria-label="'复制邀请码 ' + item.code" @click="copy(item.code)"><Copy :size="18" /></button>
          </article>
        </div>
        <StaffPager v-if="!loading && !failed" v-bind="{ page, pageSize, total }" @change="page = $event; load()" />
      </section>
    </div>
  </main>
</template>
