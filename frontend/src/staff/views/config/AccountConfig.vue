<script setup lang="ts">
import StaffPager from '@/staff/components/StaffPager.vue'
/**
 * 账号管理 — 管理员账户列表 + 创建 + 锁定/解锁
 * API: authApi.listStaffAccounts/createStaffAccount/lockStaffAccount/unlockStaffAccount
 * 后端禁止锁定自己（409 AUTH_SELF_LOCK）。
 */
import { ref, computed, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { usePageBack } from '@/shared/composables/usePageBack'
import { UserCog } from '@lucide/vue'
import { useDsToast } from '@/shared/composables'
import { ConfigCrudPage, DsPasswordField } from '@/shared/components'
import { authApi, errmsg, usePagedList, useDepartmentOptions } from '@/shared'
import { useAuthStore } from '@/stores/auth'
import { ADMIN_ROLES, ROLE_LABEL, PATIENT_ROLES, SUPER_ADMIN_ROLE, DEFAULT_STAFF_ROLE, type UserRole } from '@/shared/constants/roles'
import type { StaffAccount, StaffAccountCreateRequest } from '@/shared'
import { ACCOUNT_PAGE_SIZE, ACCOUNT_ROLES, canToggleAccount } from './accounts'
import AccountDepartmentField from './AccountDepartmentField.vue'

const router = useRouter()
const { goBack } = usePageBack('/staff/profile/config')
const route = useRoute()
const { showSuccessToast, showFailToast } = useDsToast()
const currentUser = useAuthStore().user!
/** 是否超管：超管可自由选择科室；科室管理员只能绑定本科室 */
const isSuperAdmin = currentUser.role === SUPER_ADMIN_ROLE

// 科室选项（staff 端含未公开科室），仅超管创建账户时可选
const departments = useDepartmentOptions()
const { options: deptOptions, load: loadDepts, error: deptError } = departments

const search = ref('')
const filterRole = ref<UserRole | 'all'>('all')
const filterStatus = ref<'all' | 'active' | 'locked' | 'deleted'>('all')
// 科室管理员的范围由服务端限定，包含兼任人员，不能再按主科室排除。
const filterDept = ref<number | 'all'>('all')

const formRoles = ACCOUNT_ROLES.filter(role => isSuperAdmin || !ADMIN_ROLES.includes(role))

const { items: accounts, loading, failed, page, pageSize, total, load, onFilterChange } = usePagedList<StaffAccount>({
 pageSize: ACCOUNT_PAGE_SIZE,
 search,
 fetcher: (params) => authApi.listStaffAccounts({
  ...params,
  ...(isSuperAdmin ? { include_deleted: true } : {}),
  ...(search.value.trim() ? { search: search.value.trim() } : {}),
  ...(filterRole.value !== 'all' ? { role: filterRole.value } : {}),
  ...(filterStatus.value !== 'all' ? { status: filterStatus.value } : {}),
  ...(filterDept.value !== 'all' ? { dept_id: filterDept.value } : {}),
 }),
})

watch([filterRole, filterStatus, filterDept], onFilterChange)

const totalCount = computed(() => accounts.value.length)
const activeCount = computed(() => accounts.value.filter(a => a.is_active && !a.is_deleted).length)
const lockedCount = computed(() => accounts.value.filter(a => !a.is_active && !a.is_deleted).length)
const deletedCount = computed(() => accounts.value.filter(a => a.is_deleted).length)

const heroStats = computed(() => [
 { value: totalCount.value, label: '本页' },
 { value: activeCount.value, label: '正常' },
 { value: lockedCount.value, label: '已锁定' },
 ...(isSuperAdmin ? [{ value: deletedCount.value, label: '已删除' }] : []),
])


const showEditor = ref(false)
const form = ref<StaffAccountCreateRequest>(defaultForm())

function defaultForm(): StaffAccountCreateRequest {
 // 默认选默认医护角色（NURSE）— 走角色常量，避免硬编码字面量
 // 科室管理员创建账户默认绑定本科室；超管默认不选（需手动选择）
 return { username: '', password: '', role: DEFAULT_STAFF_ROLE, dept_id: isSuperAdmin ? 0 : currentUser.dept_id }
}

function openCreate() {
 form.value = defaultForm()
 showEditor.value = true
}

async function submit() {
 const u = form.value.username.trim()
 if (!/^[\p{L}\p{N}_]{3,64}$/u.test(u)) {
 showFailToast('用户名需为 3-64 位字母、数字或下划线')
 return
 }
 if (form.value.password.length < 8 || !/\p{L}/u.test(form.value.password) || !/\p{N}/u.test(form.value.password)) {
  showFailToast('密码至少 8 位，需含字母和数字')
  return
 }
 // 超管创建医护/管理员账户必须绑定科室（患者无需科室）
 if (isSuperAdmin && !PATIENT_ROLES.includes(form.value.role) && !form.value.dept_id) {
  showFailToast('请选择科室')
  return
 }
 try {
  const dept_id = isSuperAdmin && PATIENT_ROLES.includes(form.value.role) ? 0 : form.value.dept_id
  await authApi.createStaffAccount({ ...form.value, username: u, dept_id })
  showSuccessToast('已创建')
  showEditor.value = false
  page.value = 1
  await load()
 } catch (e) {
  showFailToast(errmsg(e, '创建失败'))
 }
}

const pendingLock = ref<number | null>(null)

async function toggleLock(a: StaffAccount) {
 pendingLock.value = a.id
 try {
  if (a.is_active) {
   await authApi.lockStaffAccount(a.id)
   a.is_active = false
   showSuccessToast('已锁定')
  } else {
   await authApi.unlockStaffAccount(a.id)
   a.is_active = true
   showSuccessToast('已解锁')
  }
  if (filterStatus.value !== 'all') await load()
 } catch (e) {
  showFailToast(errmsg(e, '操作失败'))
 } finally {
  pendingLock.value = null
 }
}

// 列表保留筛选、页码与滚动位置，详情变更时清空本页，返回后按原条件重新读取。
const showingDetail = computed(() => route.name === 'staff-config-account-detail')
const selected = computed(() => accounts.value.find(a => a.id === Number(route.params.id)))
watch(showingDetail, (detail) => {
 if (detail || accounts.value.length) return
 load()
 if (isSuperAdmin) loadDepts()
}, { immediate: true })
</script>

<template>
 <RouterView v-if="showingDetail" :key="String(route.params.id)" :selected="selected" @changed="accounts = []" />
 <ConfigCrudPage
  v-else
  title="人员管理"
  :stats="heroStats"
  v-model:search="search"
  search-placeholder="搜索用户名"
  :list-count="accounts.length"
  :loading="loading"
  :failed="failed"
  @retry="load"
  empty-title="暂无匹配账号"
  :empty-icon="UserCog"
  :editor-show="showEditor"
  editor-title="新建账户"
  save-label="创建"
  @update:editor-show="showEditor = $event"
  @create="openCreate"
  @back="goBack"
  @save="submit"
  @cancel="showEditor = false"
 >
  <template #pager>
   <StaffPager v-if="!loading && !failed" v-bind="{ page, pageSize, total }" @change="page = $event; load()" />
  </template>
  <template #toolbar>
   <div class="staff-selects">
    <select v-model="filterRole" aria-label="角色" class="ds-input min-w-0">
     <option value="all">全部角色</option>
     <option v-for="r in ACCOUNT_ROLES" :key="r" :value="r">{{ ROLE_LABEL[r] }}</option>
    </select>
    <select v-model="filterStatus" aria-label="账号状态" class="ds-input min-w-0">
     <option value="all">全部状态</option>
     <option value="active">正常</option>
     <option value="locked">已锁定</option>
     <option v-if="isSuperAdmin" value="deleted">已删除</option>
    </select>
    <select v-if="isSuperAdmin && !deptError" v-model="filterDept" aria-label="主科室" class="ds-input min-w-0">
     <option value="all">全部科室</option>
     <option v-for="opt in deptOptions" :key="String(opt.id)" :value="opt.id">{{ opt.label }}</option>
    </select>
   </div>
   <button v-if="deptError" type="button" class="staff-link" @click="loadDepts">科室加载失败，点击重试</button>
  </template>

  <template #default>
   <article
    v-for="a in accounts"
    :key="a.id"
    class="ds-list-item ds-list-item--divider"
   >
    <button class="staff-person" @click="router.push({ name: 'staff-config-account-detail', params: { id: a.id }, state: { accountPage: page } })">
     <span class="staff-initial" :class="{ muted: !a.is_active || a.is_deleted }" aria-hidden="true">{{ a.username.charAt(0).toUpperCase() }}</span>
     <span class="ds-list-item__content">
      <span class="ds-list-item__title">
       {{ a.username }}<span v-if="a.id === currentUser.id" class="ml-[var(--spacer-4)] text-body-xs text-text-tertiary">（我）</span>
      </span>
      <span class="ds-list-item__meta flex-wrap">
       <span class="ds-tag ds-tag--primary ds-tag--plain">{{ ROLE_LABEL[a.role] }}</span>
       <span v-if="a.primary_dept_name" class="text-body-xs text-text-tertiary">{{ a.primary_dept_name }}</span>
       <span class="staff-status" :class="{ 'staff-urgent': a.is_deleted || !a.is_active }">{{ a.is_deleted ? '已删除' : (a.is_active ? '正常' : '已锁定') }}</span>
      </span>
     </span>
    </button>
    <div class="ds-list-item__trailing">
     <label class="ds-switch" :class="{ 'pointer-events-none opacity-50': !canToggleAccount(currentUser, a) }">
      <input type="checkbox" class="ds-switch__input" :aria-label="`启用账号 ${a.username}`" :checked="a.is_active" :disabled="!canToggleAccount(currentUser, a) || pendingLock !== null" @click.prevent="toggleLock(a)">
      <span class="ds-switch__track"><span class="ds-switch__thumb" /></span>
     </label>
    </div>
   </article>
  </template>

  <template #form>
   <div class="staff-editor-fields">
    <div class="flex flex-col gap-[var(--spacer-4)]">
     <span class="text-body-sm text-text-secondary">用户名<span class="text-[var(--status-error-default)]">*</span></span>
     <input v-model="form.username" class="ds-input" aria-label="用户名" placeholder="3-64 字符，字母/数字/下划线">
    </div>
    <div class="flex flex-col gap-[var(--spacer-4)]">
     <span class="text-body-sm text-text-secondary">密码<span class="text-[var(--status-error-default)]">*</span></span>
     <DsPasswordField v-if="showEditor" v-model="form.password" aria-label="密码" autocomplete="new-password" placeholder="至少 8 位，含字母和数字" />
    </div>
    <div>
     <span class="mb-[var(--spacer-4)] block text-body-sm text-text-secondary">角色</span>
     <div class="staff-options">
      <button v-for="role in formRoles" :key="role" type="button" :aria-pressed="form.role === role" @click="form.role = role">{{ ROLE_LABEL[role] }}</button>
     </div>
    </div>
    <AccountDepartmentField
     v-if="isSuperAdmin && !PATIENT_ROLES.includes(form.role)"
     v-model="form.dept_id" label="所属科室" :departments="departments"
    />
   </div>
  </template>
 </ConfigCrudPage>
</template>
