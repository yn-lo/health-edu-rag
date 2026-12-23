import { test, expect } from './helpers'
import type { Page } from '@playwright/test'

const stream = '**/api/public/chat/stream'
const frame = (name: string, data: unknown) => 'event: ' + name + '\ndata: ' + JSON.stringify(data) + '\n\n'
const text = '模拟窗口周一开放[资料1]。'
const draft = frame('conversation', { conversation_id: 'testconversation' }) +
  frame('answer_replaced', { mode: 'replace', text })

async function ask(page: Page, question: string) {
  await page.goto('/chat/conversation?q=' + encodeURIComponent(question))
}

test('模型不可用时仍只返回固定急症指引', { tag: '@emergency' }, async ({ page }) => {
  // 不拦截请求，验证真实服务、匿名会话和 SSE。
  const response = page.waitForResponse(stream)
  await ask(page, '我突然胸痛，呼吸困难')
  const res = await response
  expect(res.status()).toBe(200)
  const body = await res.text()
  expect(body).not.toMatch(/^event:\s*(token|error)/m)
  expect(body).toMatch(/event:\s*notice[\s\S]*event:\s*answer_replaced[\s\S]*event:\s*result[\s\S]*event:\s*done/)
  expect(body).toContain('"reject_reason":"emergency_rule"')
  await expect(page.getByText(/马上前往最近的医院急诊科/).first()).toBeVisible()
})

test('终态缺失时不显示正文且不缓存草稿', { tag: '@interrupted' }, async ({ page }) => {
  await page.route(stream, route => route.fulfill({ contentType: 'text/event-stream', body: draft }))
  await ask(page, '模拟中断')
  await expect(page.getByText(/未收到完整回答/)).toBeVisible()
  await expect(page.locator('body')).not.toContainText('模拟窗口')
  expect(await page.evaluate(() => JSON.stringify(sessionStorage))).not.toContain('模拟窗口')
})

test('完整终态显示已核验正文和对应引用', { tag: '@verified' }, async ({ page }) => {
  const body = draft + frame('result', {
    turn_id: 't', user_message_id: 'u', assistant_message_id: 'a', result_code: 'ANSWERED',
    references: [{ article_id: '22', article_version: 2, article_title: '模拟来源', content: '周一开放' }],
  }) + 'event: done\ndata: [DONE]\n\n'
  await page.route(stream, route => route.fulfill({ contentType: 'text/event-stream', body }))
  await ask(page, '模拟开放时间')
  await expect(page.locator('sup[data-cite-article="22"]')).toBeVisible()
  await expect(page.locator('body')).toContainText('模拟窗口周一开放')
})
