import { test as firstVisit, type Page } from '@playwright/test'
import { test, expect } from './helpers'

const input = (page: Page) => page.getByLabel('输入健康问题', { exact: true })

function response(page: Page, path: string, method = 'GET') {
  return page.waitForResponse(res => new URL(res.url()).pathname === path && res.request().method() === method)
}

async function send(page: Page, path = '/api/chat/stream') {
  await input(page).fill('我突然胸痛，呼吸困难')
  const [res] = await Promise.all([
    response(page, path, 'POST'),
    page.getByRole('button', { name: '发送', exact: true }).click(),
  ])
  expect(res.status()).toBe(200)
  const body = await res.text()
  expect(body).toContain('"reject_reason":"emergency_rule"')
  expect(body).toMatch(/event:\s*done/)
  await expect(page).toHaveURL(/\/chat\/conversation\/[^/?]+/)
  await expect(page.getByText(/请立即拨打 120 呼叫急救/).first()).toBeVisible()
  return res.request().postDataJSON()
}

test('匿名用户可访问首页', { tag: '@patient-home' }, async ({ page }) => {
  await page.goto('/chat')
  await expect(input(page)).toBeVisible()
})

test('患者首页加载公开科室', { tag: '@patient-depts' }, async ({ authedPagePatient: page }) => {
  const received = response(page, '/api/base/departments')
  await page.goto('/chat')
  expect((await received).status()).toBe(200)
  await expect(input(page)).toBeVisible()
})

firstVisit('首次访问确认告知后发送进入匿名对话', { tag: '@patient-anon' }, async ({ page }) => {
  await page.goto('/chat')
  const accept = page.getByRole('button', { name: '同意并继续' })
  const backdrop = page.locator('.ds-popup-backdrop')
  await expect(backdrop).toBeVisible()
  await expect(accept).toBeDisabled()
  await page.getByText('我已阅读并理解上述内容').click()
  await expect(accept).toBeEnabled()
  await accept.click()
  await expect(backdrop).toHaveCount(0)
  await page.reload()
  await expect(input(page)).toBeVisible()
  await expect(backdrop).toHaveCount(0)
  await send(page, '/api/public/chat/stream')
})

test('已登录患者发送消息创建对话', { tag: '@patient-send' }, async ({ authedPagePatient: page }) => {
  await page.goto('/chat')
  await send(page)
})

test('知识列表页加载文章', { tag: '@patient-list' }, async ({ page }) => {
  const received = response(page, '/api/wiki/articles')
  await page.goto('/wiki')
  const res = await received
  expect(res.status()).toBe(200)
  expect((await res.json()).items).toEqual(expect.any(Array))
})

test('从文章列表点击进入对应详情', { tag: '@patient-detail' }, async ({ page }) => {
  const article = { id: 22, version: 2, title: '模拟窗口说明', content: '模拟窗口开放时间', created_at: '2026-01-01' }
  await page.route('**/api/wiki/articles?*', route => route.fulfill({ json: { items: [article], total: 1 } }))
  await page.route('**/api/wiki/articles/22', route => route.fulfill({ json: article }))
  await page.goto('/wiki')
  await page.getByText(article.title, { exact: true }).first().click()
  await expect(page).toHaveURL(/\/wiki\/article\/22$/)
  await expect(page.getByText(article.content)).toBeVisible()
})

test('个人中心显示退出登录', { tag: '@patient-profile' }, async ({ authedPagePatient: page }) => {
  await page.goto('/chat/profile')
  await expect(page.getByText('退出登录')).toBeVisible()
})

test('编辑资料可单独清空出生日期，保留其他字段且表单可以提交', async ({ authedPagePatient: page }) => {
  await page.goto('/chat/profile/edit')
  const date = page.getByLabel('出生日期', { exact: true })
  await page.getByLabel('紧急联系人', { exact: true }).fill('测试联系人')
  await date.fill('1998-02-23')
  await page.getByRole('button', { name: '清空出生日期' }).tap()
  await expect(date).toHaveValue('')
  await expect(page.getByLabel('紧急联系人', { exact: true })).toHaveValue('测试联系人')
  expect(await page.locator('form').evaluate(form => (form as HTMLFormElement).checkValidity())).toBe(true)
})

test('小屏进入关于页从顶部阅读，断网返回个人中心后可重试加载资料', async ({ authedPagePatient: page }) => {
  await page.setViewportSize({ width: 320, height: 480 })
  await page.goto('/chat/profile')
  const about = page.getByRole('button', { name: '关于我们' })
  await expect(about).toBeVisible()
  await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight))
  const top = await page.evaluate(() => window.scrollY)
  expect(top).toBeGreaterThan(0)
  await about.tap()
  await expect(page).toHaveURL(/\/about$/)
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(0)
  await page.context().setOffline(true)
  await page.getByRole('button', { name: '返回' }).tap()
  await expect(page.getByRole('alert')).toContainText('资料加载失败')
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(top)
  await page.context().setOffline(false)
  const fetched = response(page, '/api/auth/profile')
  await page.getByRole('button', { name: '重新加载' }).tap()
  expect((await fetched).status()).toBe(200)
  await expect(page.getByRole('alert')).toHaveCount(0)
})

test('刷新后从历史恢复对话', { tag: '@patient-history' }, async ({ authedPagePatient: page }) => {
  await page.goto('/chat')
  await send(page)
  const id = new URL(page.url()).pathname.split('/').pop()
  const received = response(page, '/api/chat/conversations/' + id + '/messages')
  await page.reload()
  expect((await received).status()).toBe(200)
  await expect(page.getByText(/请立即拨打 120 呼叫急救/).first()).toBeVisible()
})

test('追问沿用同一会话', { tag: '@patient-followup' }, async ({ authedPagePatient: page }) => {
  await page.goto('/chat')
  await send(page)
  const id = new URL(page.url()).pathname.split('/').pop()
  expect((await send(page)).conversation_id).toBe(id)
})

test('关于页无业务 API 调用', { tag: '@patient-about' }, async ({ page }) => {
  const calls: string[] = []
  page.on('request', req => {
    const path = new URL(req.url()).pathname
    if (/^\/api\/(?:chat|wiki|staff|public\/chat)\//.test(path)) calls.push(path)
  })
  await page.goto('/about')
  await expect(page.getByRole('banner').getByRole('heading', { name: '关于我们', level: 1 })).toBeVisible()
  await page.waitForLoadState('networkidle')
  expect(calls).toEqual([])
})
