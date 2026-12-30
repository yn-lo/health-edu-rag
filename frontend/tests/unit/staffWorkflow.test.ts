import { afterEach, expect, test, vi } from 'vitest'
import { createApp, nextTick, type Component } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import * as auth from '@/shared/api/auth'
import * as staff from '@/shared/api/staffChat'
import * as wiki from '@/shared/api/wiki'
import * as config from '@/shared/api/config'
import { useDsDialog } from '@/shared/composables'
import StaffLayout from '@/shared/layouts/StaffLayout.vue'
import Dashboard from '@/staff/views/StaffDashboard.vue'
import ArticleReader from '@/staff/components/ArticleReader.vue'
import Review from '@/staff/views/ArticleReview.vue'
import Crisis from '@/staff/views/CrisisEventList.vue'
import Accounts from '@/staff/views/config/AccountConfig.vue'
import ConfigHome from '@/staff/views/config/ConfigHome.vue'
import Rag from '@/staff/views/config/RAGConfig.vue'
import ProviderForm from '@/staff/views/config/AIProviderForm.vue'
import type { StaffAccount, ArticleStaff, TokenUser, CrisisEventItem } from '@/shared'

const article = {
  id: 18, title: '示例稿件', version: 4, status: 'pending', updated_at: '2026-01-01',
  content: '<p onclick="bad()">新正文</p><script>bad()</script>',
  published_content: '<p>旧正文</p><img onerror="bad()" src="javascript:bad()">',
} as ArticleStaff

let app: ReturnType<typeof createApp>
afterEach(() => {
  app.unmount()
  vi.restoreAllMocks()
})

async function mount(component: Component, role: TokenUser['role'] = 'DEPT_ADMIN') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', name: 'staff-dashboard', component },
      ...['accounts', 'invite-codes', 'departments', 'home-questions', 'rag', 'ai-providers', 'prompts', 'safety-policy', 'safety-rules',
        'sensitive-words', 'safety-messages', 'brand', 'audit-logs'].map(
        slug => ({ path: '/config/' + slug, name: 'staff-config-' + slug, component: { template: '<div />' } }),
      ),
      ...['articles', 'article-create', 'article-review', 'references', 'crisis-events', 'feedback-stats', 'config-home', 'profile'].map(
        slug => ({ path: '/' + slug, name: 'staff-' + slug, component: { template: '<div />' } }),
      ),
    ],
  })
  await router.push('/')
  const root = document.createElement('div')
  app = createApp(StaffLayout).use(createPinia()).use(router)
  useAuthStore().user = { role, id: 1, username: '张医生', dept_id: 9 } as TokenUser
  app.mount(root)
  return { root, router }
}

test('审核稿与发布快照渲染前都过滤危险 HTML', () => {
  app = createApp(ArticleReader, { article })
  const root = document.createElement('div')
  app.mount(root)
  expect(root.textContent).toContain('新正文')
  expect(root.textContent).toContain('旧正文')
  expect(root.querySelector('script,[onclick],[onerror],[src^="javascript:"]')).toBeNull()
})

test.each(['DOCTOR', 'DEPT_ADMIN', 'SUPER_ADMIN'] as const)('%s 仅显示有权限的待办，部分失败不能显示零', async role => {
  vi.spyOn(staff, 'listCrisisEvents').mockRejectedValue(new Error('网络错误'))
  const list = vi.spyOn(wiki, 'listMyArticles').mockResolvedValue({ items: [], total: 6, legacy_review_count: 3, page: 1, page_size: 1 })
  const { root, router } = await mount(Dashboard, role)
  await vi.waitFor(() => expect(root.textContent).toContain('加载失败'))
  expect(root.querySelector('a[href="/crisis-events"]')!.querySelector('b')).toBeNull()
  expect(root.querySelector('nav')?.textContent?.includes('管理')).toBe(role !== 'DOCTOR')
  expect(root.textContent?.includes('待审文章')).toBe(role !== 'DOCTOR')
  expect(root.textContent?.includes('含历史复审 3 篇')).toBe(role !== 'DOCTOR')
  expect(list).toHaveBeenCalledWith(expect.objectContaining({ status: 'draft', only_mine: true }))
  const drafts = root.querySelector<HTMLAnchorElement>('a[href*="only_mine"]')!
  expect(drafts.textContent).toContain('6')
  drafts.click()
  await vi.waitFor(() => expect(router.currentRoute.value.query).toEqual({ status: 'draft', only_mine: 'true' }))
})

test('危机事件先查未处理，搜索跨页保留级别且回到首页', async () => {
  const list = vi.spyOn(staff, 'listCrisisEvents').mockResolvedValue({ items: [], total: 44, page: 1, page_size: 20 })
  const { root } = await mount(Crisis)
  expect(list).toHaveBeenCalledWith(expect.objectContaining({ handled: false }))
  const level = root.querySelectorAll('select')[1]!
  level.value = 'high'
  level.dispatchEvent(new Event('change'))
  await vi.waitFor(() => expect(root.textContent).toContain('下一页'))
  root.querySelectorAll<HTMLButtonElement>('nav[aria-label="分页"] button')[1]!.click()
  expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 2 }))
  const search = root.querySelector('input')!
  search.value = '模拟事件'
  search.dispatchEvent(new Event('input'))
  root.querySelector('form')!.dispatchEvent(new Event('submit'))
  expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ page: 1, level: 'high', search: '模拟事件' }))
})

test('审核先核对版本，展示全文后才可确认发布', async () => {
  vi.spyOn(wiki, 'listMyArticles').mockResolvedValue({ items: [article], total: 43, legacy_review_count: 0, page: 1, page_size: 20 })
  vi.spyOn(wiki, 'getMyArticle').mockResolvedValueOnce({ ...article, version: 5 }).mockResolvedValue(article)
  const approve = vi.spyOn(wiki, 'approveArticle').mockResolvedValue({ success: true })
  const { root } = await mount(Review)
  await vi.waitFor(() => expect(root.textContent).toContain('共 43 条'))
  root.querySelector<HTMLButtonElement>('.staff-row')!.click()
  await nextTick()
  await vi.waitFor(() => expect(root.querySelector<HTMLButtonElement>('.staff-row')?.disabled).toBe(false))
  expect(root.textContent).not.toContain('通过并发布')
  root.querySelector<HTMLButtonElement>('.staff-row')!.click()
  await vi.waitFor(() => expect(root.textContent).toContain('新正文'))
  root.querySelector<HTMLButtonElement>('.staff-actions .ds-btn--primary')!.click()
  expect(approve).not.toHaveBeenCalled()
  useDsDialog().confirm()
  await vi.waitFor(() => expect(approve).toHaveBeenCalledWith(18, 4))
})

test('历史复审显示跨页统计，确认时只提交审阅版本，成功后刷新', async () => {
  const legacy = { ...article, needs_legacy_review: true, applicable_population: '示例人群' }
  vi.spyOn(wiki, 'listMyArticles')
    .mockResolvedValueOnce({ items: [legacy], total: 41, legacy_review_count: 21, page: 1, page_size: 20 })
    .mockResolvedValue({ items: [], total: 0, legacy_review_count: 0, page: 1, page_size: 20 })
  vi.spyOn(wiki, 'getMyArticle').mockResolvedValue(legacy)
  const approve = vi.spyOn(wiki, 'approveArticle').mockResolvedValue({ success: true })
  const { root } = await mount(Review)
  await vi.waitFor(() => expect(root.textContent).toContain('含历史复审 21 篇'))
  const row = root.querySelector<HTMLButtonElement>('.staff-row')!
  expect(row.textContent).toContain('历史复审')
  row.click()
  await vi.waitFor(() => expect(root.textContent).toContain('旧版未留存已审核的适用人群'))
  expect(root.textContent).toContain('示例人群')
  root.querySelector<HTMLButtonElement>('.staff-actions .ds-btn--primary')!.click()
  expect(approve).not.toHaveBeenCalled()
  useDsDialog().confirm()
  await vi.waitFor(() => expect(root.textContent).toContain('暂无待审核文章'))
  expect(approve).toHaveBeenCalledWith(18, 4)
  expect(root.textContent).not.toContain('历史复审')
})

test('退回时绑定已审阅的版本，版本冲突后返回列表重新审核', async () => {
  const list = vi.spyOn(wiki, 'listMyArticles').mockResolvedValue({ items: [article], total: 1, legacy_review_count: 0, page: 1, page_size: 20 })
  const read = vi.spyOn(wiki, 'getMyArticle').mockResolvedValue(article)
  const reject = vi.spyOn(wiki, 'rejectArticle').mockRejectedValue({ response: { status: 409 } })
  const { root } = await mount(Review)
  await vi.waitFor(() => expect(root.querySelector('.staff-row')).toBeTruthy())
  root.querySelector<HTMLButtonElement>('.staff-row')!.click()
  await vi.waitFor(() => expect(root.textContent).toContain('退回修改'))
  root.querySelector<HTMLButtonElement>('.staff-actions .ds-btn--secondary')!.click()
  await nextTick()
  const reason = root.querySelector('textarea')!
  reason.value = '请补充来源'
  reason.dispatchEvent(new Event('input'))
  await nextTick()
  root.querySelector<HTMLButtonElement>('.staff-actions .ds-btn--primary')!.click()
  useDsDialog().confirm()
  await vi.waitFor(() => expect(list).toHaveBeenCalledTimes(2))
  expect(read).toHaveBeenCalledOnce()
  expect(reject).toHaveBeenCalledWith(18, 4, '请补充来源')
  expect(root.querySelector('textarea')).toBeNull()
})

const rag = { generation_token_budget: 32768, chunk_size: 500, chunk_overlap: 50, max_chunks: 10, top_k: 5, similarity_threshold: 0.5, rerank_enabled: true, rerank_threshold: 0.5, updated_at: '2026-01-01' }
test('科室管理员只读全院检索设置', async () => {
  vi.spyOn(config, 'getRAGConfig').mockResolvedValue(rag)
  const { root } = await mount(Rag)
  await vi.waitFor(() => expect(root.textContent).toContain('只读'))
  expect(root.querySelector('input')).toBeNull()
  expect(root.textContent).toContain('生成输入预算')
  expect(root.textContent).toContain('32768')
  expect(root.textContent).not.toContain('保存全院设置')
})

test('生成预算仅接受范围内的整数，确认后单独提交', async () => {
  vi.spyOn(config, 'getRAGConfig').mockResolvedValue(rag)
  const update = vi.spyOn(config, 'updateRAGConfig').mockResolvedValue({ ...rag, generation_token_budget: 65536 })
  const { root } = await mount(Rag, 'SUPER_ADMIN')
  await vi.waitFor(() => expect(root.querySelector('[aria-label="生成输入预算"]')).toBeTruthy())
  const input = root.querySelector<HTMLInputElement>('[aria-label="生成输入预算"]')!
  const save = root.querySelector<HTMLButtonElement>('.staff-save button')!
  expect(input.value).toBe('32768')
  for (const value of ['', '8191', '8192.5', '131073', '65536']) {
    input.value = value
    input.dispatchEvent(new Event('input'))
    await nextTick()
    expect(save.disabled).toBe(value !== '65536')
  }
  save.click()
  expect(update).not.toHaveBeenCalled()
  useDsDialog().confirm()
  await vi.waitFor(() => expect(update).toHaveBeenCalledWith({ generation_token_budget: 65536 }))
  expect(save.disabled).toBe(true)
})

test('检索加载失败禁止保存，重试成功后只提交确认过的修改', async () => {
  vi.spyOn(config, 'getRAGConfig').mockRejectedValueOnce(new Error('网络失败')).mockResolvedValue(rag)
  const update = vi.spyOn(config, 'updateRAGConfig').mockResolvedValue({ ...rag, chunk_size: 600 })
  const { root } = await mount(Rag, 'SUPER_ADMIN')
  await vi.waitFor(() => expect(root.textContent).toContain('重新加载'))
  expect(root.querySelector('input')).toBeNull()
  root.querySelector<HTMLButtonElement>('[role="alert"] button')!.click()
  await vi.waitFor(() => expect(root.querySelector('input')).toBeTruthy())
  const input = root.querySelector('input')!
  input.value = '600'
  input.dispatchEvent(new Event('input'))
  await nextTick()
  root.querySelector<HTMLButtonElement>('.ds-btn--primary')!.click()
  expect(update).not.toHaveBeenCalled()
  useDsDialog().confirm()
  await vi.waitFor(() => expect(update).toHaveBeenCalledWith({ chunk_size: 600 }))
})

test.each(['DEPT_ADMIN', 'SUPER_ADMIN'] as const)('%s 的管理入口和范围相符', async role => {
  const { root } = await mount(ConfigHome, role)
  const entries = [...root.querySelectorAll<HTMLAnchorElement>('main a')].map(link => link.getAttribute('href'))
  if (role === 'DEPT_ADMIN') {
    expect(entries).toEqual(['/config/accounts', '/config/invite-codes', '/config/home-questions', '/config/rag'])
    expect(root.textContent).toContain('只读')
  } else {
    expect(entries).toHaveLength(13)
    expect(entries).toContain('/config/home-questions')
    expect(entries).toContain('/config/safety-rules')
    expect(entries).toContain('/config/audit-logs')
  }
})

test('危机事件在填写处理记录且确认后才提交', async () => {
  const incident = { id: 42, level: 'high', handled: false, acknowledge_overdue: true, patient_name: '模拟用户' } as CrisisEventItem
  vi.spyOn(staff, 'listCrisisEvents').mockResolvedValue({ items: [incident], total: 1, page: 1, page_size: 20 })
  const handle = vi.spyOn(staff, 'handleCrisisEvent').mockResolvedValue({ success: true })
  const { root } = await mount(Crisis)
  await vi.waitFor(() => expect(root.textContent).toContain('已超时未处理'))
  const submit = root.querySelector<HTMLButtonElement>('.staff-actions button')!
  expect(submit.disabled).toBe(true)
  const textarea = root.querySelector('textarea')!
  textarea.value = '  测试处理记录  '
  textarea.dispatchEvent(new Event('input'))
  await nextTick()
  submit.click()
  expect(handle).not.toHaveBeenCalled()
  useDsDialog().confirm()
  await vi.waitFor(() => expect(handle).toHaveBeenCalledWith(42, { note: '测试处理记录' }))
})

test('人员列表保留兼任人员，正常与锁定交给服务端筛选', async () => {
  const items = [
    { id: 2, username: '兼任医师', primary_dept_id: 12, role: 'DOCTOR', is_active: true },
    { id: 3, username: '已锁护士', primary_dept_id: 9, role: 'NURSE', is_active: false },
  ] as StaffAccount[]
  const list = vi.spyOn(auth, 'listStaffAccounts').mockResolvedValue({ items, total: 2, page: 1, page_size: 50 })
  const { root } = await mount(Accounts)
  await vi.waitFor(() => expect(root.querySelectorAll('article')).toHaveLength(2))
  expect(list).toHaveBeenCalledWith({ page: 1, page_size: 50 })
  expect(root.querySelector('[aria-label="主科室"]')).toBeNull()
  const status = root.querySelector<HTMLSelectElement>('[aria-label="账号状态"]')!
  for (const [value, account] of [['active', items[0]], ['locked', items[1]]] as const) {
    list.mockResolvedValueOnce({ items: [account], total: 1, page: 1, page_size: 50 })
    status.value = value
    status.dispatchEvent(new Event('change'))
    await vi.waitFor(() => {
      expect(root.querySelectorAll('article')).toHaveLength(1)
      expect(root.querySelector('article')?.textContent).toContain(account.username)
    })
    expect(list).toHaveBeenLastCalledWith({ page: 1, page_size: 50, status: value })
  }
})

test('用户名跨页搜索与角色组合后重置到首页', async () => {
  const account = { id: 4, username: '李_医师', role: 'DOCTOR', is_active: true } as StaffAccount
  const list = vi.spyOn(auth, 'listStaffAccounts').mockResolvedValue({ items: [], total: 105, page: 1, page_size: 50 })
  const { root } = await mount(Accounts)
  await vi.waitFor(() => expect(root.textContent).toContain('共 105 条'))
  const role = root.querySelector<HTMLSelectElement>('[aria-label="角色"]')!
  role.value = account.role
  role.dispatchEvent(new Event('change'))
  await vi.waitFor(() => expect(list).toHaveBeenCalledTimes(2))
  root.querySelector<HTMLButtonElement>('nav[aria-label="分页"] button:last-child')!.click()
  await vi.waitFor(() => expect(root.textContent).toContain('第 2 / 3 页'))
  list.mockResolvedValue({ items: [account], total: 1, page: 1, page_size: 50 })
  const search = root.querySelector<HTMLInputElement>('[placeholder="搜索用户名"]')!
  search.value = ' 李_ '
  search.dispatchEvent(new Event('input'))
  await vi.waitFor(() => expect(root.textContent).toContain('李_医师'))
  expect(list).toHaveBeenLastCalledWith({ page: 1, page_size: 50, role: 'DOCTOR', search: '李_' })
  expect(root.querySelector('nav[aria-label="分页"]')).toBeNull()
})

test.each([
  [undefined, 'default', 'on', true],
  [true, 'on', 'off', false],
  [false, 'off', 'default', undefined],
] as const)('模型服务思考模式从 %s 切换后保留其他参数', async (before, shown, selected, after) => {
  const provider = {
    id: 5, name: '测试', provider_type: 'llm' as const, api_base: 'https://example.com/v1',
    model_name: 'test', api_key: '***', priority: 0, is_active: true, is_full_url: false,
    dimension: null, created_at: '', updated_at: '',
    params: { top_p: 0.8, ...(before === undefined ? {} : { enable_thinking: before }) },
  }
  vi.spyOn(config, 'getAIProvider').mockResolvedValue(provider)
  const update = vi.spyOn(config, 'updateAIProvider').mockResolvedValue(provider)
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/:id/edit', component: ProviderForm },
    { path: '/', name: 'staff-config-ai-providers', component: { template: '<div />' } },
  ] })
  await router.push('/5/edit')
  const root = document.createElement('div')
  app = createApp(ProviderForm).use(createPinia()).use(router)
  app.mount(root)
  await nextTick()
  await vi.waitFor(() => expect(root.querySelector('select[aria-label="思考模式"]')).toBeTruthy())
  const field = root.querySelector<HTMLSelectElement>('select[aria-label="思考模式"]')!
  expect(field.value).toBe(shown)
  field.value = selected
  field.dispatchEvent(new Event('change'))
  await nextTick()
  root.querySelector<HTMLButtonElement>('.staff-save .ds-btn--primary')!.click()
  await vi.waitFor(() => expect(update).toHaveBeenCalledOnce())
  expect(update.mock.calls[0][1].params).toStrictEqual(
    after === undefined ? { top_p: 0.8 } : { top_p: 0.8, enable_thinking: after },
  )
})

test('模型窗口联动校验，按窗口扣除输出预留，清空后仍保留其他参数', async () => {
  const provider = {
    id: 5, name: '测试', provider_type: 'llm' as const, api_base: 'https://example.com/v1',
    model_name: 'test', api_key: '***', priority: 0, is_active: true, is_full_url: false,
    dimension: null, created_at: '', updated_at: '',
    params: { top_p: 0.8, context_window: 131072, input_token_limit: 130048, output_token_reserve: 32768 },
  }
  vi.spyOn(config, 'getAIProvider').mockResolvedValue(provider)
  const update = vi.spyOn(config, 'updateAIProvider').mockResolvedValue(provider)
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/:id/edit', component: ProviderForm },
    { path: '/', name: 'staff-config-ai-providers', component: { template: '<div />' } },
  ] })
  await router.push('/5/edit')
  const root = document.createElement('div')
  app = createApp(ProviderForm).use(createPinia()).use(router)
  app.mount(root)
  await vi.waitFor(() => expect(root.textContent).toContain('98,304'))
  const field = (title: string) => root.querySelector<HTMLInputElement>(`input[aria-label="${title}"]`)!
  const save = root.querySelector<HTMLButtonElement>('.staff-save .ds-btn--primary')!
  field('输出预留').value = ''
  field('输出预留').dispatchEvent(new Event('input'))
  await nextTick()
  save.click()
  expect(update).not.toHaveBeenCalled()
  expect(root.textContent).toContain('同时填写')
  for (const title of ['总窗口', '输入上限']) {
    field(title).value = ''
    field(title).dispatchEvent(new Event('input'))
  }
  await nextTick()
  save.click()
  await vi.waitFor(() => expect(update).toHaveBeenCalledOnce())
  expect(update.mock.calls[0][1].params).toStrictEqual({ top_p: 0.8 })
})
