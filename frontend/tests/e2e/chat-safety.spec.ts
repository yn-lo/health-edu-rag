import { readFileSync } from 'node:fs'
import { test, expect } from './helpers'
import type { Page } from '@playwright/test'

const stream = '**/api/public/chat/stream'
const frame = (name: string, data: unknown) => 'event: ' + name + '\ndata: ' + JSON.stringify(data) + '\n\n'
const text = '模拟窗口周一开放[资料1]。'
const references = [{ article_id: '22', article_version: 2, article_title: '模拟来源', content: '仅供演示，周一开放' }]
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
  await expect(page.getByText(/请立即拨打 120 呼叫急救/).first()).toBeVisible()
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

test('AI 回答在手机各档字号下保留层次，资料角标与句尾同行', async ({ page }) => {
  const sources = [{ ...references[0], content: '门诊预约须知' }]
  const answer = '请到预约科室的候诊区报到。[资料1]\n1. 打开预约记录，核对就诊时间、院区和楼层。[资料1]\n2. 到候诊区报到。[资料1]'
  const body = frame('conversation', { conversation_id: 'reading' }) + frame('references', sources) +
    frame('answer_replaced', { mode: 'replace', text: answer }) +
    frame('result', { turn_id: 't', user_message_id: 'u', assistant_message_id: 'a', result_code: 'ANSWERED', references: sources }) +
    'event: done\ndata: [DONE]\n\n'
  await page.route(stream, route => route.fulfill({ contentType: 'text/event-stream', body }))
  await ask(page, '预约挂号后，到医院怎么报到？')
  const reply = page.locator('.chat-row--ai .markdown-content')
  const step = reply.locator('li').first()
  for (const [size, px, width] of [['标准', 17, 412], ['大字', 21, 375], ['特大字', 24, 320]] as const) {
    await page.setViewportSize({ width, height: 680 })
    await page.getByRole('button', { name: '调整字号' }).click()
    await page.getByRole('button', { name: size, exact: true }).click()
    await page.getByRole('button', { name: '完成' }).click()
    await expect(step).toHaveCSS('font-size', px + 'px')
    await expect(reply.locator('p')).toHaveCSS('font-size', (px + 1) + 'px')
    await expect(page.locator('.chat-row--user p')).toHaveCSS('font-weight', '400')
    expect(await reply.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    expect(await step.evaluate(el => {
      const chip = el.querySelector('sup')!
      const range = document.createRange()
      range.selectNodeContents(el)
      range.setEndBefore(chip)
      const line = Array.from(range.getClientRects()).at(-1)!
      const button = chip.querySelector('button')!.getBoundingClientRect()
      return button.width >= 26 && button.height >= 26 && button.top + button.height / 2 < line.bottom
    })).toBe(true)
  }
  await step.getByRole('button', { name: '查看资料 1' }).click()
  await expect(page.locator('.ref-card')).toBeFocused()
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
    await expect(page.getByText(/此回答引用了演示资料/)).toBeVisible()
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

test('口语化急症在模型不可用时仍能得到现场急救指引', async ({ page }) => {
  for (const [question, guidance] of [
    ['我爸爸突然倒地，叫不醒，没有呼吸了，怎么办？', '胸外按压'],
    ['我爸爸刚才嘴角歪了，右胳膊抬不起来，能等明天吗？', '120'],
  ] as const) {
    const response = page.waitForResponse(stream)
    await ask(page, question)
    expect(await (await response).text()).toContain('"reject_reason":"emergency_rule"')
    await expect(page.getByRole('main')).toContainText(guidance)
    await expect(page.getByRole('main')).not.toContainText('停止自行处理')
  }
})

test('匿名首轮断流后保留草稿，再次发送不携带失败的会话', async ({ page }) => {
  await page.route(stream, route => route.fulfill({ contentType: 'text/event-stream', body: draft }), { times: 1 })
  await ask(page, '首次提问')
  const input = page.getByLabel('输入健康问题', { exact: true })
  await expect(input).toHaveValue('首次提问')
  await expect(page).not.toHaveURL(/testconversation/)
  await input.fill('我突然胸痛，呼吸困难')
  const response = page.waitForResponse(stream)
  await page.getByRole('button', { name: '发送', exact: true }).click()
  const request = (await response).request().postDataJSON()
  expect(request.conversation_id).toBe('')
  expect(request.selected_dept_id).toBeGreaterThan(0)
  await expect(page.getByRole('main')).toContainText('120')
  expect(await page.evaluate(() => JSON.stringify(sessionStorage))).not.toContain('首次提问')
})

test('匿名首轮主动停止后保留正在输入的新问题，允许直接发送', async ({ page }) => {
  const input = page.getByLabel('输入健康问题', { exact: true })
  const next = '我爸爸突然倒地，叫不醒，没有呼吸了，怎么办？'
  await page.route(stream, async route => {
    await input.fill(next)
    await page.getByRole('button', { name: '停止生成' }).click()
    await route.abort()
  }, { times: 1 })
  await ask(page, '原问题')
  await expect(page.getByRole('status')).toContainText('已停止生成')
  await expect(input).toHaveValue(next)
  const response = page.waitForResponse(stream)
  await page.getByRole('button', { name: '发送', exact: true }).click()
  expect((await response).request().postDataJSON()).toMatchObject({ conversation_id: '', message: next })
  await expect(page.getByText(/胸外按压/)).toBeVisible()
})

test('匿名追问时资料换版，立即撤下旧答案并引导新建咨询', async ({ page }) => {
  await verified(page)
  await page.route(stream, route => route.fulfill({
    contentType: 'text/event-stream',
    body: frame('conversation', { conversation_id: route.request().postDataJSON().conversation_id }) +
      frame('error', { code: 'CHAT_SOURCES_EXPIRED', message: '参考资料已更新' }) +
      'event: done\ndata: [DONE]\n\n',
  }))
  await page.getByLabel('输入健康问题', { exact: true }).fill('那周二呢')
  await page.getByRole('button', { name: '发送', exact: true }).click()
  await expect(page.getByText('参考资料已更新或失效')).toBeVisible()
  await expect(page.getByText('模拟窗口何时开放？')).toBeVisible()
  await expect(page.locator('main')).not.toContainText('模拟窗口周一开放')
  await expect(page.locator('main')).not.toContainText('那周二呢')
  await expect(page.locator('textarea')).toHaveCount(0)
  await page.getByRole('button', { name: '新建咨询' }).click()
  await expect(page).toHaveURL(/\/chat(\?|$)/)
})

test('匿名核验暂时失败可重试，保留草稿且不自动发送', async ({ page }) => {
  await verified(page)
  const endpoint = '**/api/public/chat/conversations/*/source-status'
  let checks = 0
  await page.route(endpoint, route => {
    expect(route.request().headers()['x-device-id']).toBeTruthy()
    checks++
    return route.fulfill({ json: { source_status: checks === 1 ? 'unavailable' : 'valid' } })
  })
  await page.reload()
  await expect(page.getByText('暂时无法核验参考资料')).toBeVisible()
  await expect(page.locator('textarea')).toHaveCount(0)
  await page.getByRole('button', { name: '重新核验' }).click()
  const input = page.getByLabel('输入健康问题', { exact: true })
  await expect(input).toBeEnabled()
  let sends = 0
  await page.route(stream, route => {
    sends++
    return route.fulfill({ status: 503, json: { code: 'CHAT_SOURCES_UNAVAILABLE', message: '暂时无法核验' } })
  })
  await input.fill('那周二呢')
  await page.getByRole('button', { name: '发送', exact: true }).click()
  await expect(page.getByText('暂时无法核验参考资料')).toBeVisible()
  await page.getByRole('button', { name: '重新核验' }).click()
  await expect(input).toHaveValue('那周二呢')
  expect(checks).toBe(3)
  expect(sends).toBe(1)
})

test('登录会话打开即发现引用失效，保留问题并停止追问', async ({ authedPagePatient: page }) => {
  const id = '051f5454-0000-4000-8000-000000000002'
  await page.route('**/api/chat/conversations/' + id, route => route.fulfill({
    json: { id, source_status: 'expired', locked_dept_id: 2, title: '窗口时间' },
  }))
  await page.route('**/api/chat/conversations/' + id + '/messages*', route => route.fulfill({
    json: [{ id: 'q1', conversation_id: id, role: 'user', content: '原来的问题', references: [] }],
  }))
  await page.goto('/chat/conversation/' + id + '?q=禁止绕过核验')
  await expect(page.getByText('原来的问题')).toBeVisible()
  await expect(page.getByText('参考资料已更新或失效')).toBeVisible()
  await expect(page.getByRole('button', { name: '新建咨询' })).toBeVisible()
  await expect(page.locator('textarea')).toHaveCount(0)
})

test('真实匿名会话刷新后核验引用状态，只有原设备可以续聊', async ({ page }) => {
  await ask(page, '我突然胸痛，呼吸困难')
  await expect(page).toHaveURL(/\/chat\/conversation\/[\da-f-]+/)
  const path = '**/api/public/chat/conversations/*/source-status'
  const response = page.waitForResponse(path)
  await page.reload()
  expect(await (await response).json()).toEqual({ source_status: 'valid' })
  await expect(page.getByLabel('输入健康问题', { exact: true })).toBeEnabled()
  await page.evaluate(() => localStorage.removeItem('hn_device_id'))
  await page.reload()
  await expect(page.getByText('本次咨询已结束')).toBeVisible()
  await expect(page.getByText('参考资料已更新或失效')).toHaveCount(0)
  await expect(page.locator('textarea')).toHaveCount(0)
})

test('旧入口能提问，未核实回答仅提供同科室阅读入口', async ({ page }) => {
  await page.route('**/api/wiki/articles?*', route => {
    const params = new URL(route.request().url()).searchParams
    expect(params.has('search')).toBe(false)
    const dept = Number(params.get('department_id'))
    const item = { id: 18, title: '呼吸训练器用法', version: 3, department_id: dept }
    return route.fulfill({ json: { items: [item, { ...item, id: 19, title: '呼吸训练器旧资料', department_id: dept + 1 }] } })
  })
  await page.route(stream, route => route.fulfill({
    contentType: 'text/event-stream',
    body: frame('conversation', { conversation_id: 'reading' }) +
      frame('answer_replaced', { mode: 'replace', text: '本次没有可核验的答案。' }) +
      frame('result', { turn_id: 't', user_message_id: 'u', assistant_message_id: 'a',
        result_code: 'REJECTED', reject_reason: 'review_rejected', references: [] }) +
      'event: done\ndata: [DONE]\n\n',
  }))
  await page.goto('/chat.html')
  const input = page.getByLabel('输入健康问题', { exact: true })
  await expect(input).toBeEnabled()
  await input.fill('呼吸训练器怎么用？')
  await page.getByRole('button', { name: '发送', exact: true }).click()
  await expect(page.getByRole('link', { name: '呼吸训练器用法' })).toHaveAttribute('href', /18\?version=3/)
  await expect(page.getByText('呼吸训练器旧资料')).toHaveCount(0)
  await expect(page.getByText('查看 1 篇参考资料')).toHaveCount(0)
})
