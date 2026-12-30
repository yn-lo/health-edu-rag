/**
 * 认证流程 E2E 测试 - 登录、注册、退出
 */
import { test, expect } from './helpers'
import { ACCOUNTS, injectAuth } from './helpers'

test.describe('认证流程', () => {
  test('患者账号密码登录成功', { tag: '@auth-patient' }, async ({ page }) => {
    const calls: { url: string; status: number }[] = []
    page.on('response', (res) => {
      if (res.url().includes('/api/')) calls.push({ url: res.url(), status: res.status() })
    })

    await page.goto('/login')
    await page.getByLabel('用户名', { exact: true }).fill(ACCOUNTS.patient_li.username)
    await page.getByPlaceholder('请输入密码').fill(ACCOUNTS.patient_li.password)
    await page.getByRole('button', { name: '登 录', exact: true }).click()

    await expect.poll(() => calls.filter((c) => c.url.includes('/api/auth/login'))).toHaveLength(1)
    expect(calls.find((c) => c.url.includes('/api/auth/login'))?.status).toBe(200)
    await page.waitForURL('**/chat', { timeout: 15000 })
    expect(page.url()).toContain('/chat')
  })

  test('医护账号密码登录成功', { tag: '@auth-staff' }, async ({ page }) => {
    const calls: { url: string; status: number }[] = []
    page.on('response', (res) => {
      if (res.url().includes('/api/')) calls.push({ url: res.url(), status: res.status() })
    })

    await page.goto('/login')
    await page.getByLabel('用户名', { exact: true }).fill(ACCOUNTS.doctor_zhang.username)
    await page.getByText('密码', { exact: true }).tap()
    await expect(page.getByPlaceholder('请输入密码')).toBeFocused()
    await page.getByPlaceholder('请输入密码').fill(ACCOUNTS.doctor_zhang.password)
    await page.getByRole('button', { name: '登 录', exact: true }).click()

    await expect.poll(() => calls.filter((c) => c.url.includes('/api/auth/login'))).toHaveLength(1)
    expect(calls.find((c) => c.url.includes('/api/auth/login'))?.status).toBe(200)
    await page.waitForURL('**/staff', { timeout: 15000 })
    expect(page.url()).toContain('/staff')
  })

  test('错误密码登录失败显示错误信息', { tag: '@auth-wrong' }, async ({ page }) => {
    await page.goto('/login')
    await page.getByLabel('用户名', { exact: true }).fill(ACCOUNTS.patient_li.username)
    await page.getByPlaceholder('请输入密码').fill('wrongpassword')
    await page.getByRole('button', { name: '登 录', exact: true }).click()

    // 应显示错误提示（role=alert 错误块 和/或 DsToast）
    await expect(page.locator('[role="alert"], .ds-dialog, .ds-toast-icon').first()).toBeVisible({ timeout: 5000 })
    expect(page.url()).toContain('/login')
  })

  test('空表单提交显示验证错误', { tag: '@auth-empty' }, async ({ page }) => {
    await page.goto('/login')
    await page.getByRole('button', { name: '登 录', exact: true }).click()
    await expect(page.locator('[role="alert"]')).toBeVisible()
    await expect(page.locator('[role="alert"]')).toContainText('请输入用户名和密码')
    await page.getByLabel('用户名', { exact: true }).fill('test')
    await expect(page.getByRole('alert')).toHaveCount(0)
  })

  test('直达改密页，原密码错误只提交一次，退出后其他标签页不再显示个人资料', async ({ page, context }) => {
    await page.goto('/staff/change-password')
    await page.getByLabel('用户名', { exact: true }).fill(ACCOUNTS.doctor_wang.username)
    await page.getByLabel('密码', { exact: true }).fill(ACCOUNTS.doctor_wang.password)
    await page.getByRole('button', { name: '登 录', exact: true }).tap()
    await page.getByLabel('原密码', { exact: true }).fill('Wrong1234')
    await page.getByLabel('新密码', { exact: true }).fill('NewPassword1234')
    await page.getByLabel('确认新密码', { exact: true }).fill('NewPassword1234')
    const calls: string[] = []
    page.on('request', req => {
      if (req.method() === 'POST') calls.push(new URL(req.url()).pathname)
    })
    await page.getByRole('button', { name: '确认修改' }).tap()
    await expect(page.getByRole('alert')).toContainText('原密码错误')
    expect(calls).toEqual(['/api/auth/change-password'])
    await page.getByRole('button', { name: '返回' }).tap()
    await expect(page).toHaveURL(/\/staff\/profile$/)

    const tab = await context.newPage()
    await tab.goto('/staff/profile/edit')
    await tab.getByRole('button', { name: '返回' }).tap()
    await expect(tab).toHaveURL(/\/staff\/profile$/)
    await expect(tab.getByText(ACCOUNTS.doctor_wang.username)).toBeVisible()
    const dashboard = await context.newPage()
    await dashboard.goto('/staff')
    await expect(dashboard.getByRole('button', { name: '刷新待办' })).toBeVisible()
    await tab.getByRole('button', { name: '退出登录' }).tap()
    await expect(page.getByLabel('用户名', { exact: true })).toBeVisible()
    await expect(page.getByText(ACCOUNTS.doctor_wang.username)).toHaveCount(0)
    await expect(dashboard.getByLabel('用户名', { exact: true })).toBeVisible()
  })

  test('注册时阅读协议后返回，表单保留且密码未写入浏览器存储', { tag: '@auth-register' }, async ({ page }) => {
    await page.goto('/chat/register')
    const password = 'Form1234!'
    await page.getByLabel('用户名', { exact: true }).fill('form_test')
    await page.getByLabel('密码', { exact: true }).fill(password)
    await page.getByLabel('确认密码', { exact: true }).fill(password)
    await page.getByLabel('邀请码', { exact: true }).fill('012345')
    for (const title of ['用户协议', '隐私政策']) {
      await page.getByRole('link', { name: '《' + title + '》' }).tap()
      await expect(page.getByRole('heading', { name: title, exact: true })).toBeVisible()
      expect(await page.evaluate(() => JSON.stringify([location.href, history.state, localStorage, sessionStorage]))).not.toContain(password)
      await page.getByRole('button', { name: '返回' }).tap()
      await expect(page.getByLabel('用户名', { exact: true })).toHaveValue('form_test')
      await expect(page.getByLabel('密码', { exact: true })).toHaveValue(password)
      await expect(page.getByLabel('确认密码', { exact: true })).toHaveValue(password)
      await expect(page.getByLabel('邀请码', { exact: true })).toHaveValue('012345')
      await expect(page.getByRole('checkbox')).not.toBeChecked()
    }
  })

  test('已登录用户退出登录', { tag: '@auth-logout' }, async ({ page }) => {
    await injectAuth(page, ACCOUNTS.patient_li)
    await page.goto('/chat/profile')
    await page.waitForLoadState('networkidle')

    const calls: { url: string; status: number }[] = []
    page.on('response', (res) => {
      if (res.url().includes('/api/')) calls.push({ url: res.url(), status: res.status() })
    })

    await page.getByText('退出登录').click()
    await expect.poll(() => calls.filter((c) => c.url.includes('/api/auth/logout'))).toHaveLength(1)
    expect(calls.find(c => c.url.includes('/api/auth/logout'))?.status).toBe(200)
    await page.waitForURL('**/login', { timeout: 10000 })
  })
})
