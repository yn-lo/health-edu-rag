import { SUPER_ADMIN_ROLE } from '../../src/shared/constants/roles'
import type { Page } from '@playwright/test'
import { test, expect, ACCOUNTS, injectAuth } from './helpers'

const articles = '/api/staff/wiki/articles'
const events = '/api/staff/chat/crisis-events'

function response(page: Page, path: string, method = 'GET') {
  return page.waitForResponse(res =>
    new URL(res.url()).pathname === path && res.request().method() === method)
}

async function checkWidth(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
}

test('医生工作台只显示本人的草稿入口', { tag: '@staff-home' }, async ({ authedPageStaff: page }) => {
  const counts = Promise.all([response(page, events), response(page, articles)])
  await page.goto('/staff')
  const [crisis, drafts] = await counts
  expect(crisis.status()).toBe(200)
  expect(drafts.status()).toBe(200)
  expect(new URL(crisis.url()).searchParams.get('handled')).toBe('false')
  expect(new URL(drafts.url()).searchParams.get('only_mine')).toBe('true')
  await expect(page.getByRole('link', { name: /我的草稿/ })).toContainText(String((await drafts.json()).total))
  await expect(page.getByRole('navigation')).not.toContainText('管理')
  await checkWidth(page)
})

test('危机统计失败能重试，不能显示为零', { tag: '@staff-retry' }, async ({ page }) => {
  await seedDoctor(page)
  await page.route('**' + events + '?*', route => route.fulfill({ status: 403, json: { message: '测试拒绝' } }))
  await page.goto('/staff')
  const row = page.getByRole('link', { name: /未处理危机/ })
  await expect(row).toContainText('加载失败')
  await expect(row.locator('b')).toHaveCount(0)
  await page.route('**' + events + '?*', route => route.fulfill({ json: { items: [], total: 0 } }))
  await page.getByRole('button', { name: '刷新待办' }).click()
  await expect(row.locator('b')).toHaveText('0')
})

test('知识库保留从待办进入的筛选范围', { tag: '@staff-filter' }, async ({ authedPageStaff: page }) => {
  await page.goto('/staff')
  await expect(page.getByRole('button', { name: '刷新待办' })).toBeEnabled()
  const list = response(page, articles)
  await page.getByRole('link', { name: /我的草稿/ }).click()
  const res = await list
  expect(res.status()).toBe(200)
  const query = new URL(res.url()).searchParams
  expect(query.get('only_mine')).toBe('true')
  expect(query.get('status')).toBe('draft')
  await expect(page.getByLabel('仅看我的')).toBeChecked()
  await checkWidth(page)
})

test('医生新建页显示所属科室', { tag: '@staff-dept' }, async ({ authedPageStaff: page }) => {
  const visible = response(page, '/api/base/departments')
  await page.goto('/staff/articles/new')
  expect((await visible).status()).toBe(200)
  await expect(page.getByPlaceholder('请输入文章标题')).toBeVisible()
  await expect(page.locator('select.ds-select').first()).toBeDisabled()
  await expect(page.locator('select.ds-select').first()).toHaveValue(/^[1-9]\d*$/)
  await checkWidth(page)
})

async function writeArticle(page: Page, action: string, title = '流程验证 ' + Date.now()) {
  await page.goto('/staff/articles/new')
  await page.getByPlaceholder('请输入文章标题').fill(title)
  await page.getByPlaceholder('请输入文章摘要...').fill('流程验证摘要')
  const editor = page.locator('.tiptap[contenteditable="true"]')
  await expect(editor).toBeVisible()
  await editor.fill('仅供自动化测试使用的示例正文')
  const created = response(page, articles, 'POST')
  await page.getByRole('button', { name: action, exact: true }).click()
  const res = await created
  expect(res.status()).toBe(201)
  const article = await res.json()
  expect(article.title).toBe(title)
  expect(article.content).toContain('示例正文')
  expect(article.id).toBeGreaterThan(0)
  return article.id
}

test('文章存为草稿后回到知识库', { tag: '@staff-draft' }, async ({ authedPageStaff: page }) => {
  await writeArticle(page, '存为草稿')
  await expect(page).toHaveURL(/\/staff\/articles$/)
})

test('清空富文本或填写超长来源时不提交文章', async ({ authedPageStaff: page }) => {
  const writes: string[] = []
  page.on('request', req => { if (req.method() === 'POST' && req.url().endsWith(articles)) writes.push(req.url()) })
  await page.goto('/staff/articles/new')
  await page.getByLabel('文章标题').fill('正文校验')
  const editor = page.locator('.tiptap')
  await editor.fill('即将清空')
  await editor.fill('')
  await page.getByRole('button', { name: '存为草稿' }).tap()
  await expect(page.getByText('请输入文章正文')).toBeVisible()
  await editor.fill('   ')
  await page.getByRole('button', { name: '提交审核' }).tap()
  await expect(editor).toBeFocused()
  await editor.fill('测试正文')
  await page.getByLabel('知识来源').fill('字'.repeat(256))
  await page.getByRole('button', { name: '存为草稿' }).tap()
  await expect(page.getByText('知识来源不能超过 255 字')).toBeVisible()
  expect(writes).toEqual([])
})

test('超管新建文章可选择科室，编辑锁定科室并回填跨科引用申请设置', async ({ page }) => {
  await injectAuth(page, ACCOUNTS.admin)
  await page.setViewportSize({ width: 320, height: 568 })
  await page.goto('/staff/articles/new')
  const dept = page.getByLabel('所属科室')
  await dept.selectOption({ label: '全科医学科' })
  await page.getByLabel('文章标题').fill('跨科申请 ' + Date.now())
  await page.locator('.tiptap').fill('测试正文')
  const allow = page.getByLabel('允许跨科引用申请')
  await expect(allow).not.toBeChecked()
  await page.locator('.ds-switch-row').tap()
  const created = response(page, articles, 'POST')
  await page.getByRole('button', { name: '存为草稿' }).tap()
  const article = await (await created).json()
  expect(article.allow_reference).toBe(true)
  await page.waitForURL('**/staff/articles')
  await page.goto('/staff/articles/' + article.id + '/edit')
  await expect(dept).toHaveValue(String(article.department_id))
  await expect(dept).toBeDisabled()
  await expect(allow).toBeChecked()
  await page.locator('.ds-switch-row').tap()
  const updated = response(page, articles + '/' + article.id, 'PUT')
  await page.getByRole('button', { name: '保存修改' }).tap()
  expect((await (await updated).json()).allow_reference).toBe(false)
  await expect(page).toHaveURL(/\/staff\/articles$/)
})

test('创建并提交审核的文章 ID 一致', { tag: '@staff-submit' }, async ({ authedPageStaff: page }) => {
  const submitted = page.waitForResponse(res =>
    res.request().method() === 'POST' && res.url().endsWith('/submit'))
  const id = await writeArticle(page, '提交审核')
  const res = await submitted
  expect(new URL(res.url()).pathname).toBe(articles + '/' + id + '/submit')
  expect(res.status()).toBe(200)
  await expect(page).toHaveURL(/\/staff\/articles$/)
})

test('管理员审核只查询待审核文章', { tag: '@staff-review' }, async ({ page }) => {
  await injectAuth(page, ACCOUNTS.dept_admin)
  const pending = response(page, articles)
  await page.goto('/staff/articles/review')
  const res = await pending
  expect(res.status()).toBe(200)
  expect(new URL(res.url()).searchParams.get('status')).toBe('pending')
  await expect(page.getByRole('heading', { name: '文章审核' })).toBeVisible()
})

test('科室管理员只有全院检索读取权限', { tag: '@staff-permission' }, async ({ page }) => {
  const { access } = await injectAuth(page, ACCOUNTS.dept_admin)
  await page.goto('/staff/profile/config')
  await expect(page.getByRole('link', { name: /模型服务/ })).toHaveCount(0)
  const path = '/api/staff/config/rag'
  const read = response(page, path)
  await page.getByRole('link', { name: /知识检索/ }).click()
  expect((await read).status()).toBe(200)
  await expect(page.getByText(/全院共用 · 只读/)).toBeVisible()
  await expect(page.locator('input')).toHaveCount(0)
  const denied = await page.request.put(path, { headers: { Authorization: 'Bearer ' + access }, data: {} })
  expect(denied.status()).toBe(403)
  await checkWidth(page)
})

async function seedAdmin(page: Page) {
  await page.addInitScript(role => {
    localStorage.setItem('hn_access_token', 'test')
    localStorage.setItem('hn_user', JSON.stringify({ id: 1, role, username: 'admin' }))
  }, SUPER_ADMIN_ROLE)
}

test('筛选备用模型时保留主备顺序，取消停用仍留在列表', async ({ page }) => {
  await seedAdmin(page)
  const providers = ['院内问答模型', '备用问答模型'].map((name, index) => ({
    id: index + 1, name, provider_type: 'llm', priority: index, is_active: true, model_name: 'qa-' + index,
  }))
  await page.route('**/api/staff/config/ai-providers', route => route.fulfill({ json: providers }))
  await page.goto('/staff/profile/config/ai-providers')
  await page.getByRole('searchbox').fill('备用')
  const result = page.getByRole('article')
  await expect(result).toHaveCount(1)
  await expect(result).toContainText('备用 1')
  await result.locator('label').click()
  await page.getByRole('button', { name: '取消', exact: true }).click()
  await expect(result.getByRole('checkbox')).toBeChecked()
  await expect(page).toHaveURL(/ai-providers$/)
})

test('新建模板保存后打开详情，取消再编辑保留已保存的内容', async ({ page }) => {
  await seedAdmin(page)
  const path = '/api/staff/config/prompts'
  const created = {
    id: 9, version: 3, type: 'system', content: '自定义问答口吻', is_active: false,
    created_at: '2026-12-23T09:00:00Z', updated_at: '2026-12-23T09:00:00Z',
  }
  await page.route('**' + path + '/effective', route => route.fulfill({
    json: { source: 'default', persona: '初始口吻', guardrails: '固定规则' },
  }))
  await page.route('**' + path + '?*', route => route.fulfill({ json: { items: [created], total: 1 } }))
  await page.route('**' + path, route => route.fulfill({ status: 201, json: created }))
  await page.goto('/staff/profile/config/prompts/new')
  const content = page.getByPlaceholder('你是一个健康宣教助手…')
  await expect(content).toHaveValue('初始口吻')
  await content.fill(created.content)
  const submitted = page.waitForRequest(req => req.url().endsWith(path) && req.method() === 'POST')
  await page.getByRole('button', { name: '保存', exact: true }).click()
  expect((await submitted).postDataJSON()).toMatchObject({ content: created.content, is_active: false })
  await expect(page).toHaveURL(/prompts\/9$/)
  await expect(page.getByRole('heading', { name: '模板详情' })).toBeVisible()
  await page.getByRole('button', { name: '编辑', exact: true }).click()
  await content.fill('未保存的修改')
  await page.getByRole('button', { name: '取消' }).click()
  await expect(page.getByText(created.content, { exact: true })).toBeVisible()
})

test('安全话术跨组编辑保留内容，必填项缺失时定位到对应组', async ({ page }) => {
  await seedAdmin(page)
  const messages = {
    emergency_message: '紧急响应', crisis_response: '危机响应', rejection_message: '拒答',
    no_knowledge_message: '未找到资料', system_error_message: '系统异常', safety_warning_message: '安全提示',
    updated_at: '2026-01-01T10:00:00Z',
  }
  const path = '/api/staff/config/safety-messages'
  await page.route('**' + path, route => route.fulfill({ json: messages }))
  await page.goto('/staff/profile/config/safety-messages')
  const emergency = page.getByRole('textbox', { name: '紧急响应话术' })
  await emergency.fill('')
  const output = page.getByRole('button', { name: '回答与服务异常' })
  await output.click()
  await page.getByRole('textbox', { name: '无知识话术' }).fill('更新后的资料提示')
  const save = page.getByRole('button', { name: '保存', exact: true })
  await save.click()
  await expect(emergency).toBeVisible()
  await emergency.fill(messages.emergency_message)
  const updated = response(page, path, 'PUT')
  await save.click()
  const body = (await updated).request().postDataJSON()
  expect(body.no_knowledge_message).toBe('更新后的资料提示')
  expect(body.emergency_message).toBe(messages.emergency_message)
})

test('窄屏安全规则可切换状态、编辑并取消删除', async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 780 })
  await seedAdmin(page)
  const path = '/api/staff/config/safety-rules'
  const rule = { id: 7, name: '诊断越权检测', category: 'diagnosis', action: 'block',
    pattern: '示例匹配表达式'.repeat(6), replacement: '', description: '', is_active: true }
  const writes: string[] = []
  await page.route('**' + path + '?*', route => route.fulfill({ json: { items: [rule], total: 1 } }))
  await page.route('**' + path + '/7', route => {
    writes.push(route.request().method())
    return route.fulfill({ json: { ...rule, is_active: false } })
  })
  await page.goto('/staff/profile/config/safety-rules')
  const pattern = page.locator('article code')
  await expect(pattern).toHaveText(rule.pattern)
  expect(await pattern.evaluate(el => el.clientWidth)).toBeGreaterThan(260)
  await checkWidth(page)
  const toggle = page.getByRole('switch', { name: '启用诊断越权检测' })
  const updated = response(page, path + '/7', 'PUT')
  await toggle.click()
  expect((await updated).request().postDataJSON()).toEqual({ is_active: false })
  await expect(toggle).not.toBeChecked()

  const more = page.getByRole('button', { name: /更多操作/ })
  await more.click()
  await page.getByRole('button', { name: '编辑', exact: true }).click()
  const editor = page.getByRole('dialog', { name: '编辑安全规则' })
  await expect(editor.getByPlaceholder('如 诊断越权检测')).toHaveValue(rule.name)
  await editor.getByRole('button', { name: '取消' }).click()
  await expect(editor).toBeHidden()
  await more.click()
  await page.getByRole('button', { name: '删除', exact: true }).click()
  await expect(page.getByText('确认删除')).toBeVisible()
  await page.getByRole('button', { name: '取消', exact: true }).click()
  await expect(pattern).toBeVisible()
  expect(writes).toEqual(['PUT'])
})

test('危机列表默认查询未处理事件', { tag: '@staff-events' }, async ({ authedPageStaff: page }) => {
  const list = response(page, events)
  await page.goto('/staff/crisis-events')
  const res = await list
  expect(res.status()).toBe(200)
  expect(new URL(res.url()).searchParams.get('handled')).toBe('false')
  await expect(page.getByLabel('处理状态')).toHaveValue('pending')
})

async function seedDoctor(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem('hn_access_token', 'test')
    localStorage.setItem('hn_user', JSON.stringify({ id: 7, role: 'DOCTOR', dept_id: 1, username: '测试医生' }))
  })
  await page.route('**' + articles + '?*', route => route.fulfill({ json: { items: [], total: 0 } }))
}

test('危机处理要求记录和确认，取消不提交', { tag: '@staff-crisis' }, async ({ page }) => {
  await seedDoctor(page)
  const incident = { id: 7, patient_name: '模拟用户', level: 'high', handled: false,
    triggered_content: '流程测试', created_at: '2026-01-01T10:00:00Z', acknowledge_overdue: true }
  const records: unknown[] = []
  await page.route('**' + events + '?*', route => route.fulfill({
    json: { total: records.length ? 0 : 1, items: records.length ? [] : [incident] },
  }))
  await page.route('**' + events + '/7/handle', route => {
    records.push(route.request().postDataJSON())
    return route.fulfill({ json: { success: true } })
  })
  await page.goto('/staff/crisis-events')
  await expect(page.getByText('已超时未处理')).toBeVisible()
  const resolve = page.getByRole('button', { name: '记录并标记已处理' })
  await expect(resolve).toBeDisabled()
  await page.getByLabel('处理记录').fill('模拟处理完成')
  await resolve.click()
  await page.getByRole('button', { name: '取消' }).click()
  await expect(resolve).toBeEnabled()
  expect(records).toEqual([])
  await resolve.click()
  await page.getByRole('button', { name: '确认完成' }).click()
  await expect(page.getByText('没有符合条件的危机事件')).toBeVisible()
  expect(records).toEqual([{ note: '模拟处理完成' }])
})

test('个人中心加载资料并退出登录', { tag: '@staff-logout' }, async ({ authedPageStaff: page }) => {
  const profile = response(page, '/api/auth/profile')
  await page.goto('/staff/profile')
  expect((await profile).status()).toBe(200)
  await expect(page.getByText('doctor_zhang')).toBeVisible()
  const logout = response(page, '/api/auth/logout', 'POST')
  await page.getByRole('button', { name: '退出登录' }).click()
  expect((await logout).ok()).toBeTruthy()
  await page.waitForURL('**/login')
})

test('未保存文章返回可取消，保留内容后仍能保存', async ({ authedPageStaff: page }) => {
  await page.goto('/staff')
  await page.getByText('新建文章', { exact: true }).click()
  const title = page.getByPlaceholder('请输入文章标题')
  await title.fill('未保存文章')
  await page.locator('.tiptap').fill('尚未保存的测试正文')
  await page.getByRole('button', { name: '返回' }).click()
  await page.getByRole('button', { name: '继续编辑' }).click()
  await expect(title).toHaveValue('未保存文章')
  await page.goBack()
  await page.getByRole('button', { name: '继续编辑' }).click()
  await expect(page.locator('.tiptap')).toContainText('尚未保存的测试正文')
  await page.getByRole('button', { name: '存为草稿' }).click()
  await expect(page).toHaveURL(/\/staff\/articles$/)
})

test('作者能查看退回意见和完整正文，删除后返回筛选列表', async ({ page, browser }) => {
  await injectAuth(page, ACCOUNTS.nurse_liu)
  const title = '退回测试 ' + Date.now()
  const id = await writeArticle(page, '提交审核', title)
  await page.waitForURL('**/staff/articles')
  // 两位用户使用独立浏览器上下文，避免跨标签页同步登录态。
  const reviewer = await browser.newPage()
  await injectAuth(reviewer, ACCOUNTS.dept_admin)
  await reviewer.goto('/staff/articles/review')
  await reviewer.getByRole('button', { name: new RegExp(title) }).click()
  await expect(reviewer.getByRole('article')).toContainText('全科医学科')
  await expect(reviewer.getByRole('article')).toContainText('nurse_liu')
  await reviewer.getByRole('button', { name: '退回修改' }).click()
  const comment = '请补充参考资料'
  await reviewer.getByLabel('退回原因').fill(comment)
  await reviewer.getByRole('button', { name: '确认退回' }).click()
  const rejected = response(reviewer, articles + '/' + id + '/reject', 'POST')
  await reviewer.locator('.ds-dialog').getByRole('button', { name: '确认退回' }).click()
  expect((await rejected).status()).toBe(200)
  await reviewer.close()

  await page.goto('/staff/articles?status=draft&only_mine=true')
  const row = page.getByRole('button', { name: new RegExp(title) })
  await expect(row).toContainText(comment)
  await row.click()
  await expect(page).toHaveURL('/staff/articles/' + id + '?status=draft&only_mine=true')
  await expect(page.getByRole('region', { name: '文章管理信息' })).toContainText(comment)
  await expect(page.getByRole('article')).toContainText('流程验证摘要')
  await expect(page.locator('.markdown-body')).toContainText('示例正文')
  await expect(page.getByRole('region', { name: '切片检查' })).toHaveCount(0)
  await page.getByRole('button', { name: '编辑文章' }).click()
  await expect(page).toHaveURL('/staff/articles/' + id + '/edit')
  await expect(page.getByText(comment, { exact: false })).toBeVisible()
  await page.getByRole('button', { name: '删除', exact: true }).click()
  await page.locator('.ds-dialog').getByRole('button', { name: '删除' }).click()
  await expect(page).toHaveURL('/staff/articles?status=draft&only_mine=true')
  await expect(row).toHaveCount(0)
  await page.goBack()
  await expect(page).toHaveURL('/staff/articles?status=draft&only_mine=true')
  await expect(page.getByRole('heading', { name: '知识库' })).toBeVisible()
})

const published = {
  id: 64, status: 'published', version: 4, title: '文章排版校对', author_id: 7, author_name: '测试医生',
  department_name: '全科医学科', department_id: 1, source: '示例资料', applicable_population: '示例读者',
  summary: '这是文章摘要。', published_at: '2026-12-01T00:00:00Z', view_count: 36, cover_url: '',
  content_risk: 'normal', updated_at: '2026-12-01T00:00:00Z', featured_rank: 0,
  content: '<h2>校对要点</h2><p style="text-align: center">示例段落</p><ol><li><p>第一项</p></li><li><p>第二项</p></li></ol>',
}

test('详情可重试切片失败，区分空结果和有数据，编辑和预览不再加载切片', async ({ page }) => {
  await seedDoctor(page)
  await page.setViewportSize({ width: 320, height: 640 })
  const path = articles + '/' + published.id
  await page.route('**/api/base/departments', route => route.fulfill({ json: [{ id: 1, name: published.department_name }] }))
  await page.route('**' + path, route => route.fulfill({ json: published }))
  let requests = 0
  await page.route('**' + path + '/chunks', route => {
    requests++
    if (requests === 1) return route.fulfill({ status: 403, json: { message: '模拟请求失败' } })
    const items = requests === 2 ? [] : [{
      id: 5, chunk_index: 0, version: 4, content: '第一条切片正文', content_hash: '0123456789', created_at: published.published_at,
    }]
    return route.fulfill({ json: { items, total: items.length } })
  })
  await page.goto('/staff/articles/64')
  await expect(page.getByRole('heading', { name: '文章详情' })).toBeVisible()
  await expect(page.getByRole('article')).toContainText('示例段落')
  const panel = page.getByRole('region', { name: '切片检查' })
  await page.getByRole('button', { name: '切片', exact: true }).click()
  await expect(panel).toBeInViewport()
  await expect(panel.getByRole('alert')).toContainText('切片加载失败')
  await expect(panel).not.toContainText('暂无切片')
  await panel.getByRole('button', { name: '重试' }).click()
  await expect(panel).toContainText('暂无切片')
  await panel.getByRole('button', { name: '刷新' }).click()
  await panel.getByRole('button', { name: /共 1 片/ }).click()
  const first = panel.getByRole('button', { name: /第一条切片正文/ })
  await first.click()
  await expect(first).toHaveAttribute('aria-expanded', 'true')
  await expect(first).toContainText('01234567')
  await page.route('**' + path + '/revectorize', route => route.fulfill({ json: { success: true } }))
  await panel.getByRole('button', { name: '重新切片' }).click()
  const queued = response(page, path + '/revectorize', 'POST')
  await page.locator('.ds-dialog').getByRole('button', { name: '重新切片' }).click()
  expect((await queued).status()).toBe(200)
  await expect(page.getByText(/重新切片任务已提交/)).toBeVisible()
  await checkWidth(page)
  await page.getByRole('button', { name: '编辑文章' }).click()
  await expect(page.getByLabel('文章标题')).toHaveValue(published.title)
  await page.getByLabel('文章标题').fill('编辑中标题')
  await page.getByRole('button', { name: '预览' }).click()
  await expect(page.getByRole('article')).toContainText('编辑中标题')
  await expect(page.locator('.markdown-body ol li')).toHaveCount(2)
  await expect(panel).toHaveCount(0)
  await checkWidth(page)
  await page.goBack()
  await expect(page.getByLabel('文章标题')).toHaveValue('编辑中标题')
  expect(requests).toBe(3)
})

test('同科室只读详情沿用发布快照，不请求编辑稿和切片', async ({ page }) => {
  await seedDoctor(page)
  const item = { ...published, author_id: 9, published_content: '同事已发布的内容', review_comment: '内部意见' }
  await page.route('**' + articles + '?*', route => route.fulfill({ json: { items: [item], total: 1 } }))
  const requests: string[] = []
  page.on('request', req => { if (req.url().includes('/wiki/articles/64')) requests.push(req.url()) })
  await page.goto('/staff/articles')
  await page.getByRole('button', { name: /文章排版校对/ }).click()
  await expect(page.getByRole('article')).toContainText(item.published_content)
  expect(await page.evaluate(() => JSON.stringify(history.state))).not.toContain(item.published_content)
  await page.reload()
  await expect(page.getByRole('article')).toContainText(item.published_content)
  await expect(page.locator('main')).not.toContainText('示例段落')
  await expect(page.getByRole('button', { name: '编辑文章' })).toHaveCount(0)
  await expect(page.getByRole('region', { name: '切片检查' })).toHaveCount(0)
  expect(requests).toEqual([])
})

test('知识库详情保留搜索、科室、状态和滚动位置，患者与医护端正文排版一致', async ({ page }) => {
  await seedAdmin(page)
  await page.setViewportSize({ width: 360, height: 640 })
  const items = Array.from({ length: 20 }, (_, i) => ({ ...published, id: 51 + i, title: '排版示例 ' + (51 + i) }))
  await page.route('**/api/staff/base/departments', route => route.fulfill({ json: [{ id: 1, name: published.department_name, parent_id: null }] }))
  await page.route('**' + articles + '?*', route => route.fulfill({ json: { items, total: items.length } }))
  await page.route('**' + articles + '/64', route => route.fulfill({ json: published }))
  await page.route('**' + articles + '/64/chunks', route => route.fulfill({ json: { items: [], total: 0 } }))
  await page.goto('/staff/articles?status=published')
  await page.getByRole('button', { name: '全部科室' }).click()
  await page.getByRole('listitem').filter({ hasText: /^全科医学科/ }).click()
  const filtered = page.waitForRequest(req => {
    const query = new URL(req.url()).searchParams
    return query.get('search') === '排版' && query.get('department_id') === '1' && query.get('status') === 'published'
  })
  await page.getByRole('searchbox').fill('排版')
  await filtered
  const row = page.getByRole('button', { name: /排版示例 64/ })
  await row.evaluate(el => el.scrollIntoView({ block: 'center' }))
  const position = await page.evaluate(() => window.scrollY)
  expect(position).toBeGreaterThan(0)
  await row.click()
  await expect(page).toHaveURL('/staff/articles/64?status=published')
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(page.getByRole('navigation')).toHaveCount(0)
  await expect(page.getByRole('article')).toContainText(published.title)
  const layout = () => page.getByRole('article').evaluate(el =>
    Array.from(el.querySelectorAll('h2, aside, p, ol, li, .care-entry-meta'), node => {
      const style = getComputedStyle(node)
      return [node.tagName, node.clientWidth, node.clientHeight, style.fontSize, style.lineHeight, style.color,
        style.margin, style.padding, style.textAlign, style.listStyleType]
    }))
  const staffLayout = await layout()
  await page.getByRole('button', { name: '返回' }).click()
  await expect(page.getByRole('searchbox')).toHaveValue('排版')
  await expect(page.getByRole('button', { name: published.department_name, exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '已发布', exact: true })).toHaveAttribute('aria-pressed', 'true')
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(position)
  await page.route('**/api/wiki/articles/64', route => route.fulfill({ json: published }))
  await page.goto('/wiki/article/64')
  await expect(page.getByRole('article')).toContainText(published.title)
  expect(await layout()).toEqual(staffLayout)
})

test('创建时预览自动摘要和未保存的排版，继续编辑保留草稿', async ({ authedPageStaff: page }) => {
  const writes: string[] = []
  page.on('request', req => { if (req.url().includes(articles) && req.method() !== 'GET') writes.push(req.url()) })
  await page.goto('/staff/articles/new')
  await page.getByLabel('文章标题').fill('文章排版')
  const body = '文字与标点 & '.repeat(12)
  await page.locator('.tiptap').fill(body)
  await page.getByRole('button', { name: '居中' }).click()
  await page.getByPlaceholder('如 高血压患者、孕产妇，可留空').fill('测试人群')
  await page.getByRole('button', { name: '预览' }).click()
  const article = page.getByRole('article')
  await expect(article).toContainText('文章排版')
  await expect(article).toContainText('适用人群 测试人群')
  await expect(article.locator('aside p').last()).toHaveText(body.slice(0, 100))
  await expect(article.locator('.markdown-body p')).toHaveCSS('text-align', 'center')
  expect(await page.evaluate(() => JSON.stringify([location.href, localStorage, sessionStorage, history.state]))).not.toContain('文字与标点')
  await page.getByRole('button', { name: '继续编辑' }).click()
  await expect(page.locator('.tiptap')).toHaveText(body)
  await expect(page.getByLabel('文章标题')).toHaveValue('文章排版')
  expect(writes).toEqual([])
})
