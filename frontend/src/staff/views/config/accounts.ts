import type { StaffAccount, TokenUser } from '@/shared'
import { ADMIN_ROLES, PATIENT_ROLES, STAFF_ROLES, SUPER_ADMIN_ROLE } from '@/shared/constants/roles'

export const ACCOUNT_PAGE_SIZE = 50
export const ACCOUNT_ROLES = [...STAFF_ROLES, ...PATIENT_ROLES]

// 科室管理员可以查看兼任人员，但只能锁定或解锁主科室在本科的非管理员。
export function canToggleAccount(user: TokenUser, account: StaffAccount) {
  return !account.is_deleted && account.id !== user.id && (user.role === SUPER_ADMIN_ROLE ||
    (account.primary_dept_id === user.dept_id && !ADMIN_ROLES.includes(account.role)))
}
