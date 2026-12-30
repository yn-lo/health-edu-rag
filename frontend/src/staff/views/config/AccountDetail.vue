<script setup lang="ts">
/**
 * 账号详情 — 查看账户信息 + 重置密码 + 锁定/解锁 + 删除
 * API: authApi.listStaffAccounts/resetStaffAccountPassword/lockStaffAccount/unlockStaffAccount/deleteStaffAccount
 */
import { ref, computed, onMounted } from 'vue'
import { useRoute } from 'vue-router'
import { usePageBack } from '@/shared/composables/usePageBack'
import { UserCog, Shield, Building2, Lock, Unlock, RotateCcw, Trash2, Pencil, RotateCcwSquare } from '@lucide/vue'
import { useDsToast, useDsDialog } from '@/shared/composables'
import { AppHeader, DsPasswordField, PasswordStrength, DsPopup, LoadingState } from '@/shared/components'
import { authApi, errmsg, fmtDateTime, useDepartmentOptions } from '@/shared'
import { useAuthStore } from '@/stores/auth'
import { ROLE_LABEL, SUPER_ADMIN_ROLE, DEFAULT_STAFF_ROLE, type UserRole } from '@/shared/constants/roles'
import type { StaffAccount } from '@/shared'
import { ACCOUNT_PAGE_SIZE, ACCOUNT_ROLES, canToggleAccount } from './accounts'
import AccountDepartmentField from './AccountDepartmentField.vue'

const { goBack } = usePageBack('/staff/profile/config/accounts')
const route = useRoute()
const currentUser = useAuthStore().user!
const isSuperAdmin = currentUser.role === SUPER_ADMIN_ROLE
const { showSuccessToast, showFailToast } = useDsToast()
const { showConfirmDialog } = useDsDialog()

const props = defineProps<{ selected?: StaffAccount }>()
const emit = defineEmits<{ changed: [] }>()
const account = ref<StaffAccount | null>(props.selected ? { ...props.selected } : null)
const loading = ref(false)
const failure = ref('')

const accountId = Number(route.params.id)
const isSelf = computed(() => account.value?.id === currentUser.id)
const canEdit = computed(() => isSuperAdmin && !isSelf.value && !account.value?.is_deleted)

// 修改科室弹窗
const showDeptDialog = ref(false)
const departments = useDepartmentOptions()
const { loading: loadingDepts, error: deptError } = departments
const selectedDeptId = ref(0)
const savingDept = ref(false)

async function load() {
  loading.value = true
  failure.value = ''
  try {
    // 先查来源页。筛选或直接访问时页码可能不同，按 UserRepo.List 的 ID 升序二分定位。
    let page = window.history.state?.accountPage ?? 1
    let first = 1
    let last = Infinity
    while (first <= last) {
      const { items, total } = await authApi.listStaffAccounts({
        page, page_size: ACCOUNT_PAGE_SIZE, include_deleted: isSuperAdmin,
      })
      account.value = items.find(a => a.id === accountId) ?? null
      if (account.value) break
      last = Math.min(last, Math.ceil(total / ACCOUNT_PAGE_SIZE))
      if (!items.length || items[0]!.id > accountId) last = Math.min(last, page - 1)
      else if (items[items.length - 1]!.id < accountId) first = page + 1
      else break
      page = Math.floor((first + last) / 2)
    }
  } catch (e) {
    failure.value = errmsg(e, '账户加载失败')
  } finally {
    loading.value = false
  }
}

function openDeptDialog() {
  if (!account.value) return
  selectedDeptId.value = account.value.primary_dept_id
  showDeptDialog.value = true
  departments.load()
}

async function submitDept() {
  if (!account.value) return
  if (!selectedDeptId.value) {
    showFailToast('请选择科室')
    return
  }
  savingDept.value = true
  try {
    const updated = await authApi.updateStaffAccountDept(account.value.id, selectedDeptId.value)
    account.value = updated
    emit('changed')
    showSuccessToast('科室已更新')
    showDeptDialog.value = false
  } catch (e) {
    showFailToast(errmsg(e, '更新失败'))
  } finally {
    savingDept.value = false
  }
}

// 修改角色弹窗（仅超管）
const showRoleDialog = ref(false)
const selectedRole = ref<UserRole>(DEFAULT_STAFF_ROLE)
const savingRole = ref(false)

function openRoleDialog() {
  if (!account.value) return
  selectedRole.value = account.value.role
  showRoleDialog.value = true
}

async function submitRole() {
  if (!account.value) return
  savingRole.value = true
  try {
    const updated = await authApi.updateStaffAccountRole(account.value.id, selectedRole.value)
    account.value = updated
    emit('changed')
    showSuccessToast('角色已更新')
    showRoleDialog.value = false
  } catch (e) {
    showFailToast(errmsg(e, '更新失败'))
  } finally {
    savingRole.value = false
  }
}

// 恢复软删除账户（仅超管）
const restoring = ref(false)

async function restoreAccount() {
  if (!account.value) return
  try {
    await showConfirmDialog({
      title: '确认恢复',
      message: `确定要恢复账户 ${account.value.username} 吗？恢复后该账户将重新启用。`,
    })
  } catch (e) {
    if (e === 'cancel') return
    throw e
  }
  restoring.value = true
  try {
    const updated = await authApi.restoreStaffAccount(account.value.id)
    account.value = updated
    emit('changed')
    showSuccessToast('已恢复')
  } catch (e) {
    showFailToast(errmsg(e, '恢复失败'))
  } finally {
    restoring.value = false
  }
}

async function toggleLock() {
  if (!account.value) return
  try {
    if (account.value.is_active) {
      await showConfirmDialog({ title: '确认锁定', message: `确定要锁定账户 ${account.value.username} 吗？` })
      await authApi.lockStaffAccount(account.value.id)
      account.value.is_active = false
      showSuccessToast('已锁定')
    } else {
      await authApi.unlockStaffAccount(account.value.id)
      account.value.is_active = true
      showSuccessToast('已解锁')
    }
    emit('changed')
  } catch (e: unknown) {
    if (e === 'cancel') return
    showFailToast(errmsg(e, '操作失败'))
  }
}

const showResetDialog = ref(false)
const newPassword = ref('')
const resetting = ref(false)

function openResetDialog() {
  newPassword.value = ''
  showResetDialog.value = true
}

async function submitReset() {
  if (!account.value) return
  if (newPassword.value.length < 8 || !/\p{L}/u.test(newPassword.value) || !/\p{N}/u.test(newPassword.value)) {
    showFailToast('密码至少 8 位，需含字母和数字')
    return
  }
  resetting.value = true
  try {
    await authApi.resetStaffAccountPassword(account.value.id, newPassword.value)
    showSuccessToast('密码已重置')
    showResetDialog.value = false
    newPassword.value = ''
  } catch (e) {
    showFailToast(errmsg(e, '重置失败'))
  } finally {
    resetting.value = false
  }
}

async function deleteAccount() {
  if (!account.value) return
  try {
    await showConfirmDialog({
      title: '确认删除',
      message: `确定要删除账户 ${account.value.username} 吗？该账户将无法登录，超级管理员可在“已删除”中恢复。`,
      danger: true,
    })
  } catch (e) {
    if (e === 'cancel') return
    throw e
  }
  try {
    await authApi.deleteStaffAccount(account.value.id)
    emit('changed')
    showSuccessToast('已删除')
    goBack()
  } catch (e) {
    showFailToast(errmsg(e, '删除失败'))
  }
}

onMounted(() => {
  if (!account.value) load()
})
</script>

<template>
  <main class="staff-page">
    <AppHeader title="账号详情" @back="goBack" />

    <LoadingState v-if="loading" />
    <div v-else-if="failure" role="alert" class="staff-state">
      {{ failure }}
      <button class="ds-btn ds-btn--secondary" @click="load">重新加载</button>
    </div>

    <div v-else-if="account" class="staff-content">
      <section class="staff-panel staff-profile staff-identity">
        <div class="staff-row">
          <span class="staff-avatar" aria-hidden="true">{{ account.username.charAt(0).toUpperCase() }}</span>
          <div class="min-w-0">
            <h2>
              {{ account.username }}<span v-if="isSelf" class="ml-[var(--spacer-4)] text-body-xs">（我）</span>
            </h2>
            <div class="mt-[var(--spacer-4)] flex items-center gap-[var(--spacer-8)]">
              <span class="ds-tag ds-tag--primary">{{ ROLE_LABEL[account.role] }}</span>
              <span class="text-body-sm">
                {{ account.is_deleted ? '已删除' : (account.is_active ? '正常' : '已锁定') }}
              </span>
            </div>
          </div>
        </div>
      </section>

      <section>
        <h2>账户信息</h2>
        <div class="ds-list rounded-[var(--radius-card-large)] bg-[var(--bg-base-default)] overflow-hidden">
          <div class="ds-list-item ds-list-item--divider">
            <span class="staff-icon">
              <Shield :size="20" />
            </span>
            <div class="ds-list-item__content">
              <span class="ds-list-item__title">角色</span>
              <span class="ds-list-item__meta">{{ ROLE_LABEL[account.role] }}</span>
            </div>
            <button v-if="canEdit" class="staff-link" aria-label="修改角色" @click="openRoleDialog"><Pencil :size="16" />修改</button>
          </div>
          <div class="ds-list-item ds-list-item--divider">
            <span class="staff-icon">
              <Building2 :size="20" />
            </span>
            <div class="ds-list-item__content">
              <span class="ds-list-item__title">科室</span>
              <span class="ds-list-item__meta">{{ account.primary_dept_name || '未绑定' }}</span>
            </div>
            <button v-if="isSuperAdmin && !account.is_deleted" class="staff-link" aria-label="修改科室" @click="openDeptDialog"><Pencil :size="16" />修改</button>
          </div>
          <div class="ds-list-item ds-list-item--divider">
            <span class="staff-icon">
              <Unlock v-if="account.is_active && !account.is_deleted" :size="20" class="text-[var(--status-success-default)]" />
              <Lock v-else :size="20" />
            </span>
            <div class="ds-list-item__content">
              <span class="ds-list-item__title">账户状态</span>
              <span class="ds-list-item__meta">{{ account.is_deleted ? '已删除' : (account.is_active ? '正常' : '已锁定') }}</span>
            </div>
            <div class="ds-list-item__trailing">
              <label class="ds-switch" :class="{ 'pointer-events-none opacity-50': !canToggleAccount(currentUser, account) }">
                <input type="checkbox" class="ds-switch__input" :checked="account.is_active" :disabled="!canToggleAccount(currentUser, account)" aria-label="启用账号" @click.prevent="toggleLock">
                <span class="ds-switch__track"><span class="ds-switch__thumb" /></span>
              </label>
            </div>
          </div>
          <div v-if="canEdit" class="ds-list-item">
            <span class="staff-icon">
              <RotateCcw :size="20" />
            </span>
            <div class="ds-list-item__content">
              <span class="ds-list-item__title">密码</span>
              <span class="ds-list-item__meta">••••••••</span>
            </div>
            <div class="ds-list-item__trailing">
              <button type="button" class="staff-link" @click="openResetDialog">重置</button>
            </div>
          </div>
        </div>
      </section>

      <section>
        <h2>系统信息</h2>
        <div class="ds-list rounded-[var(--radius-card-large)] bg-[var(--bg-base-default)] overflow-hidden">
          <div class="ds-list-item">
            <span class="ds-list-item__content">
              <span class="ds-list-item__title">创建时间</span>
              <span class="ds-list-item__meta">{{ fmtDateTime(account.created_at) }}</span>
            </span>
          </div>
        </div>
      </section>

      <section v-if="isSuperAdmin && !isSelf">
        <button v-if="account.is_deleted" type="button" class="ds-btn ds-btn--primary ds-btn--block" :disabled="restoring" @click="restoreAccount">
          <RotateCcwSquare :size="16" />
          {{ restoring ? '恢复中…' : '恢复账户' }}
        </button>
        <button v-else type="button" class="ds-btn ds-btn--block staff-urgent staff-panel" @click="deleteAccount">
          <Trash2 :size="16" />
          删除账户
        </button>
      </section>
    </div>

    <div v-else class="flex flex-col items-center py-20">
      <span class="flex h-14 w-14 items-center justify-center rounded-[var(--radius-full)] bg-[var(--bg-brand-light)]">
        <UserCog :size="28" class="text-icon-brand" />
      </span>
      <p class="mt-[var(--spacer-12)] text-body-base font-medium text-text">账户不存在</p>
      <p class="mt-[var(--spacer-4)] text-body-sm text-text-tertiary">该账户可能已被删除</p>
    </div>

    <DsPopup v-model:show="showResetDialog">
      <div class="staff-sheet" role="dialog" aria-label="重置密码" :inert="!showResetDialog">
        <h3>重置密码</h3>
        <p class="mb-[var(--spacer-12)] text-body-sm text-text-secondary">
          为 <strong class="text-text">{{ account?.username }}</strong> 设置新密码，重置后旧密码立即失效。
        </p>
        <div class="flex flex-col gap-[var(--spacer-4)]">
          <span class="text-body-sm text-text-secondary">新密码<span class="text-[var(--status-error-default)]">*</span></span>
          <DsPasswordField v-if="showResetDialog" v-model="newPassword" aria-label="新密码" autocomplete="new-password" placeholder="至少 8 位，含字母和数字" />
        </div>
        <div class="mt-[var(--spacer-8)]">
          <PasswordStrength :password="newPassword" />
        </div>
        <div class="staff-commit">
          <button type="button" class="ds-btn ds-btn--secondary ds-btn--block" @click="showResetDialog = false">取消</button>
          <button type="button" class="ds-btn ds-btn--primary ds-btn--block" :disabled="resetting" @click="submitReset">{{ resetting ? '重置中…' : '确认重置' }}</button>
        </div>
      </div>
    </DsPopup>

    <DsPopup v-model:show="showDeptDialog">
      <div class="staff-sheet" role="dialog" aria-label="修改科室" :inert="!showDeptDialog">
        <h3>修改科室</h3>
        <p class="mb-[var(--spacer-12)] text-body-sm text-text-secondary">
          为 <strong class="text-text">{{ account?.username }}</strong> 设置主科室。
        </p>
        <AccountDepartmentField v-model="selectedDeptId" label="主科室" :departments="departments" />
        <div class="staff-commit">
          <button type="button" class="ds-btn ds-btn--secondary ds-btn--block" @click="showDeptDialog = false">取消</button>
          <button type="button" class="ds-btn ds-btn--primary ds-btn--block" :disabled="savingDept || loadingDepts || !!deptError" @click="submitDept">{{ savingDept ? '保存中…' : '保存' }}</button>
        </div>
      </div>
    </DsPopup>

    <DsPopup v-model:show="showRoleDialog">
      <div class="staff-sheet" role="dialog" aria-label="修改角色" :inert="!showRoleDialog">
        <h3>修改角色</h3>
        <p class="mb-[var(--spacer-12)] text-body-sm text-text-secondary">
          为 <strong class="text-text">{{ account?.username }}</strong> 设置新角色。
        </p>
        <div class="staff-options">
          <button
            v-for="opt in ACCOUNT_ROLES"
            :key="opt"
            type="button"
            :aria-pressed="selectedRole === opt"
            @click="selectedRole = opt"
          >
            {{ ROLE_LABEL[opt] }}
          </button>
        </div>
        <div class="staff-commit">
          <button type="button" class="ds-btn ds-btn--secondary ds-btn--block" @click="showRoleDialog = false">取消</button>
          <button type="button" class="ds-btn ds-btn--primary ds-btn--block" :disabled="savingRole" @click="submitRole">{{ savingRole ? '保存中…' : '保存' }}</button>
        </div>
      </div>
    </DsPopup>
  </main>
</template>
