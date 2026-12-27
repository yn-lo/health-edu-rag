import { readFileSync } from 'node:fs'
import { test, expect } from './helpers'
import type { Page } from '@playwright/test'

const stream = '**/api/public/chat/stream'
const frame = (name: string, data: unknown) => 'event: ' + name + '\ndata: ' + JSON.stringify(data) + '\n\n'
const text = '模拟窗口周一开放[资料1]。'
const references = [{ article_id: '22', article_version: 2, article_title: '模拟来源', content: '周一开放' }]
const draft = frame('conversation', { conversation_id: 'testconversation' }) +
  frame('references', references) +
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

async function verified(page: Page) {
  // 联合门禁回放后端本次测试的原始流。单独运行浏览器套件时使用固定样例。
  const body = process.env.CHAT_E2E_FIXTURE
    ? readFileSync(process.env.CHAT_E2E_FIXTURE, 'utf8')
    : draft + frame('result', {
      turn_id: 't', user_message_id: 'u', assistant_message_id: 'a', result_code: 'ANSWERED', references,
    }) + 'event: done\ndata: [DONE]\n\n'
  const result = body.match(/^event: result\ndata: (.+)$/m)
  expect(result).not.toBeNull()
  const { article_id: id, article_version: version } = JSON.parse(result![1]!).references[0]
  await page.route(stream, route => route.fulfill({ contentType: 'text/event-stream', body }))
  await ask(page, '模拟窗口何时开放？')
  const chip = page.locator(`sup[data-cite-article="${id}"]`)
  await expect(chip).toBeVisible()
  await expect(page.locator('body')).toContainText('模拟窗口周一开放')
  return { id, version, chip, card: page.locator(`.ref-card[data-article-id="${id}"]`) }
}

test('点击引用查看对应版本', { tag: '@verified' }, async ({ page }) => {
  const { id, version, chip, card } = await verified(page)
  await page.route('**/api/wiki/articles/' + id, route => route.fulfill({
    json: { id: Number(id), version, title: '模拟来源', content: '本版资料原文' },
  }))
  await expect(card).toBeHidden()
  await chip.click()
  await expect(card).toBeVisible()
  await card.click()
  await expect(page).toHaveURL(`/wiki/article/${id}?version=${version}`)
  await expect(page.getByText('本版资料原文')).toBeVisible()
})

test('引用资料已更新时拒绝展示新版', { tag: '@stale' }, async ({ page }) => {
  const { id, version, card } = await verified(page)
  await page.route('**/api/wiki/articles/' + id, route => route.fulfill({
    json: { id: Number(id), version: version + 1, title: '模拟来源', content: '不匹配的新版本' },
  }))
  await page.getByText('查看 1 篇参考资料').click()
  await card.click()
  await expect(page).toHaveURL(`/wiki/article/${id}?version=${version}`)
  await expect(page.getByText('引用的资料版本已变更，请重新提问')).toBeVisible()
  await expect(page.locator('body')).not.toContainText('不匹配的新版本')
})

for (const version of [2, 3]) {
  test('针对第 ' + version + ' 版提问时核对正文实际引用版本', async ({ page }) => {
    const body = draft + frame('result', {
      turn_id: 't', user_message_id: 'u', assistant_message_id: 'a', result_code: 'ANSWERED', references,
    }) + 'event: done\ndata: [DONE]\n\n'
    await page.route(stream, route => route.fulfill({ contentType: 'text/event-stream', body }))
    await page.route('**/api/wiki/articles/22', route => route.fulfill({
      json: { id: 22, version, title: '模拟来源', content: '模拟资料正文', department_id: 2 },
    }))
    await page.goto('/wiki/article/22')
    await page.getByRole('button', { name: '针对本文提问' }).click()
    const input = page.getByLabel('输入健康问题', { exact: true })
    await expect(input).toHaveValue('')
    await expect(page.getByLabel('选择科室', { exact: true })).toContainText('心血管内科')
    await input.fill('周几开放')
    const request = page.waitForRequest(stream)
    await page.getByRole('button', { name: '发送', exact: true }).click()
    expect((await request).postDataJSON()).toMatchObject({
      selected_dept_id: 2, message: '关于《模拟来源》（第' + version + '版），周几开放',
    })
    await expect(page.locator('.care-verification')).toContainText(version === 2 ? '已引用本文，版本一致' : '未引用所选版本')
    expect(decodeURI(page.url())).not.toContain('周几开放')
    await input.fill('下一个问题')
    await page.getByRole('button', { name: '知识库', exact: true }).click()
    await page.getByRole('button', { name: '聊天', exact: true }).click()
    await expect(input).toHaveValue('下一个问题')
    await page.getByRole('button', { name: '选择科室' }).click()
    await page.getByRole('button', { name: '全科医学科' }).click()
    await page.getByRole('button', { name: '开启新对话' }).click()
    await expect(page.getByLabel('选择科室', { exact: true })).toContainText('全科医学科')
    await expect(input).toHaveValue('')
  })
}
