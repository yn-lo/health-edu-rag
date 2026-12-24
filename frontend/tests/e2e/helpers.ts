/**
 * E2E 测试共享工具 — 认证、API 断言、等待策略
 */
import { test as base, expect, type Page, type APIRequestContext } from '@playwright/test'

// 镜像 src/shared/utils/consent.ts 的私有常量（该模块不导出：仅测试引用的导出会命中 AC-ARCH-FE-12 死代码门禁）。
// 漂移自检：版本/键名不一致时 hasAcceptedConsent() 失效，患者端用例会因同意弹层拦截点击而显式失败。
const CONSENT_VERSION = '2026-09-23'
const CONSENT_STORAGE_KEY = 'hn_consent_version'

/** 测试账号凭据（来自 TestAccounts.vue / 后端种子数据） */
export const ACCOUNTS = {
  patient_li: { username: 'patient_li', password: 'password123', portal: 'PATIENT' as const },
  patient_wang: { username: 'patient_wang', password: 'password123', portal: 'PATIENT' as const },
  patient_zhao: { username: 'patient_zhao', password: 'password123', portal: 'PATIENT' as const },
  doctor_zhang: { username: 'doctor_zhang', password: 'password123', portal: 'STAFF' as const },
  doctor_wang: { username: 'doctor_wang', password: 'password123', portal: 'STAFF' as const },
  nurse_liu: { username: 'nurse_liu', password: 'password123', portal: 'STAFF' as const },
  dept_admin: { username: 'dept_admin', password: 'password123', portal: 'STAFF' as const },
  admin: { username: 'admin', password: 'Pass1234', portal: 'STAFF' as const },
} as const

export type AccountKey = keyof typeof ACCOUNTS

/** 通过 API 直接登录，返回 token 并写入 localStorage（跳过 UI 流程，加速测试） */
export async function apiLogin(request: APIRequestContext, account: typeof ACCOUNTS[AccountKey]) {
  // 统一登录端点：/api/auth/login（后端不校验角色，按 role 自动路由）
  const res = await request.post('/api/auth/login', { data: { username: account.username, password: account.password } })
  expect(res.ok(), `登录 ${account.username} 应成功`).toBeTruthy()
  const body = await res.json()
  expect(body.access).toBeTruthy()
  expect(body.refresh).toBeTruthy()
  return { access: body.access as string, refresh: body.refresh as string, user: body.user as Record<string, unknown> }
}

/** 在页面上注入 token（绕过 UI 登录流程） */
export async function injectAuth(page: Page, account: typeof ACCOUNTS[AccountKey]) {
  const { access, refresh, user } = await apiLogin(page.request, account)
  // hn_user 必须一并注入：route-guard 从 localStorage 读取角色，缺失则重定向 /login
  await page.addInitScript(([a, r, u]) => {
    localStorage.setItem('hn_access_token', a)
    localStorage.setItem('hn_refresh_token', r)
    localStorage.setItem('hn_user', u)
  }, [access, refresh, JSON.stringify(user)] as const)
  return { access, refresh }
}

/** 扩展 test fixture：提供已登录的 page */
export const test = base.extend<{
  authedPagePatient: Page
  authedPageStaff: Page
}>({
  // 在每个测试文件创建 page 时预置，避免模块级 beforeEach 仅对首次导入的文件生效。
  page: async ({ page }, use) => {
    await page.addInitScript(
      ([key, version]) => localStorage.setItem(key, version),
      [CONSENT_STORAGE_KEY, CONSENT_VERSION] as const,
    )
    await use(page)
  },
  authedPagePatient: async ({ page }, use) => {
    await injectAuth(page, ACCOUNTS.patient_li)
    await use(page)
  },
  authedPageStaff: async ({ page }, use) => {
    await injectAuth(page, ACCOUNTS.doctor_zhang)
    await use(page)
  },
})

export { expect }
