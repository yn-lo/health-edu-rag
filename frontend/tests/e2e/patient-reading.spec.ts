import { test as firstVisit, type Page } from '@playwright/test'
import { test, expect } from './helpers'

const article = {
  id: 22, version: 2, department_id: 2, department_name: '心血管内科',
  title: '门诊复诊前如何查看上次预约记录和准备本次就诊需要携带的材料？',
  content: '## 准备材料\n\n1. 预约记录\n2. 就诊资料',
}
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true })
const field = (page: Page) => page.getByLabel('输入健康问题', { exact: true })

firstVisit('首次使用可先放大告知，确认前不发送链接里的问题', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 })
  let sent = false
  await page.route('**/api/public/chat/stream', route => { sent = true; return route.abort() })
  await page.goto('/chat/conversation?q=hello')
  const notice = page.getByRole('dialog', { name: '使用前请了解' })
  await notice.getByRole('button', { name: '调整字号' }).click()
  await button(page, '特大字').click()
  await expect(page.locator('.care-size-preview')).toHaveCSS('font-size', '24px')
  await button(page, '完成').click()
  await expect(notice.locator('li').first()).toHaveCSS('font-size', '20px')
  await expect(button(page, '同意并继续')).toBeDisabled()
  expect(sent).toBe(false)
  await page.goto('/chat')
  await page.getByText('我已阅读并理解上述内容').click()
  await button(page, '同意并继续').click()
  await expect(field(page)).toHaveCSS('font-size', '24px')
})

test('特大字保留问答草稿、搜索科室与阅读位置，访客可找回已收藏文章', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 })
  const items = Array.from({ length: 12 }, (_, i) => ({ ...article, id: article.id + i - 1 }))
  await page.route('**/api/wiki/articles?*', route => route.fulfill({ json: { items, total: items.length } }))
  await page.route('**/api/wiki/articles/22', route => route.fulfill({ json: article }))
  await page.goto('/chat')
  await button(page, '调整字号').click()
  await button(page, '特大字').click()
  await button(page, '完成').click()
  const draft = '我还没有写完的问题'
  await field(page).fill(draft)
  await button(page, '知识库').click()
  await button(page, '心血管内科').click()
  const search = page.getByRole('searchbox', { name: '搜索健康文章' })
  const found = page.waitForRequest(req => {
    const url = new URL(req.url())
    return url.searchParams.get('search') === '复诊' && url.searchParams.get('department_id') === '2'
  })
  await search.fill('复诊')
  await found
  const title = page.locator('.care-entry h3').nth(1)
  await expect(title).toHaveCSS('font-size', '24px')
  expect(await title.evaluate(el => el.scrollHeight <= el.clientHeight && el.scrollWidth <= el.clientWidth)).toBe(true)
  const list = page.locator('.care-results')
  await list.evaluate(el => { el.scrollTop = 90 })
  await expect(title).toBeInViewport({ ratio: 1 })
  await title.click()
  await expect(page.locator('.markdown-body li').first()).toHaveCSS('font-size', '24px')
  await expect(page.locator('.markdown-body ol')).toHaveCSS('list-style-type', 'decimal')
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320)
  await button(page, '收藏').click()
  await button(page, '更多操作').click()
  await button(page, '点赞').click()
  await button(page, '关闭').click()
  await button(page, '返回').click()
  await expect(search).toHaveValue('复诊')
  await expect(button(page, '心血管内科')).toHaveAttribute('aria-pressed', 'true')
  await expect.poll(() => list.evaluate(el => el.scrollTop)).toBe(90)
  await button(page, '聊天').click()
  await expect(field(page)).toHaveValue(draft)
  expect(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage, location.href]))).not.toContain(draft)
  await button(page, '知识库').click()
  await button(page, '我的收藏').click()
  await page.getByRole('dialog', { name: '我的收藏' }).getByRole('link').click()
  await page.waitForURL('**/wiki/article/22')
  await page.reload()
  await expect(button(page, '收藏')).toHaveAttribute('aria-pressed', 'true')
  await button(page, '更多操作').click()
  await expect(button(page, '点赞')).toHaveAttribute('aria-pressed', 'true')
  await expect(page.locator('.markdown-body li').first()).toHaveCSS('font-size', '24px')
})

test('语音输入经确认后只填草稿，文章朗读支持慢速和停止', async ({ page }) => {
  await page.addInitScript(() => {
    class Recognition {
      onresult!: (event: unknown) => void
      onend!: () => void
      start() {
        this.onresult({ results: [[{ transcript: '模拟语音' }]] })
        this.onend()
      }
    }
    Object.defineProperty(window, 'SpeechRecognition', { value: Recognition })
    Object.defineProperty(window, 'speechSynthesis', { value: {
      speak: (utterance: SpeechSynthesisUtterance) => {
        document.body.dataset.speech = utterance.rate + '-' + utterance.text
      },
      cancel: () => { delete document.body.dataset.speech },
    } })
  })
  await page.route('**/api/wiki/articles/22', route => route.fulfill({ json: article }))
  await page.goto('/chat')
  await field(page).fill('问题')
  await button(page, '语音输入').click()
  await expect(field(page)).toHaveValue('问题')
  await button(page, '开始说话').click()
  await expect(field(page)).toHaveValue('问题模拟语音')
  await expect(button(page, '发送')).toBeEnabled()
  await button(page, '调整字号').click()
  await page.getByRole('switch', { name: '关怀模式' }).click()
  await expect(page.getByRole('switch', { name: '关怀模式' })).toBeChecked()
  await button(page, '完成').click()
  await expect(field(page)).toHaveValue('问题模拟语音')
  await page.goto('/wiki/article/22')
  await page.getByLabel('朗读语速').selectOption({ label: '慢速' })
  await button(page, '朗读').click()
  await expect(page.locator('body')).toHaveAttribute('data-speech', '0.75-' + article.title)
  await page.getByLabel('朗读语速').selectOption({ label: '快速' })
  await expect(page.locator('body')).toHaveAttribute('data-speech', '1.25-' + article.title)
  await button(page, '停止朗读').click()
  await expect(page.locator('body')).not.toHaveAttribute('data-speech')
})

test('默认首页保留简洁输入，关怀模式可切回并恢复独立字号', async ({ page }) => {
  await page.route('**/api/public/home-questions?*', route => route.fulfill({
    json: [{ text: '复诊要带什么？', icon: 'clipboard', enabled: true }],
  }))
  await page.setViewportSize({ width: 320, height: 640 })
  await page.goto('/chat')
  await expect(button(page, '发送')).toHaveCount(0)
  await expect(field(page)).toHaveCSS('font-size', '17px')
  const wave = page.locator('.care-orb span').first()
  await expect(wave).toHaveCSS('animation-name', 'care-wave')
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await expect(wave).toHaveCSS('animation-name', 'none')
  await button(page, '复诊要带什么？').click()
  await expect(button(page, '发送').locator('.lucide-send')).toBeVisible()
  await expect(field(page)).toHaveValue('复诊要带什么？')
  await button(page, '调整字号').click()
  const toggle = page.getByRole('switch', { name: '关怀模式' })
  await toggle.click()
  await expect(page.locator('.care-size-preview')).toHaveCSS('font-size', '21px')
  await button(page, '特大字').click()
  await button(page, '完成').click()
  await expect(button(page, '发送')).toHaveText('发送')
  await expect(field(page)).toHaveValue('复诊要带什么？')
  await page.reload()
  await expect(field(page)).toHaveValue('')
  await expect(field(page)).toHaveCSS('font-size', '24px')
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320)
  await button(page, '调整字号').click()
  await toggle.click()
  await button(page, '完成').click()
  await expect(button(page, '发送')).toHaveCount(0)
  await expect(field(page)).toHaveCSS('font-size', '17px')
})

test('聊天与知识库共享一次科室请求，保留各自的筛选和选中项', async ({ page }) => {
  let requests = 0
  await page.route('**/api/public/departments', route => {
    requests++
    return route.fulfill({ json: [
      { id: 1, name: '公开科室', is_public: true, is_active: true },
      { id: 2, name: '默认科室', is_public: true, is_active: true, is_default: true },
      { id: 3, name: '仅供浏览', is_public: false, is_active: true },
    ] })
  })
  await page.goto('/chat?mode=knowledge')
  await expect(button(page, '全部科室')).toHaveAttribute('aria-pressed', 'true')
  await button(page, '仅供浏览').click()
  await button(page, '聊天').click()
  await expect(button(page, '选择科室')).toContainText('默认科室')
  await button(page, '选择科室').click()
  const picker = page.getByRole('dialog', { name: '选择科室' })
  await expect(picker.getByText('仅供浏览')).toHaveCount(0)
  await picker.getByText('公开科室').click()
  await button(page, '知识库').click()
  await expect(button(page, '仅供浏览')).toHaveAttribute('aria-pressed', 'true')
  await button(page, '聊天').click()
  await expect(button(page, '选择科室')).toContainText('公开科室')
  expect(requests).toBe(1)
})

test('科室请求失败后可以在知识库重试，聊天同步恢复', async ({ page }) => {
  await page.route('**/api/public/departments', route => route.fulfill({ status: 400 }), { times: 1 })
  await page.goto('/chat')
  await expect(field(page)).toBeDisabled()
  await button(page, '知识库').click()
  await button(page, '重新加载科室').click()
  await expect(button(page, '心血管内科')).toBeVisible()
  await button(page, '聊天').click()
  await expect(field(page)).toBeEnabled()
})
