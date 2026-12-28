import { test, vi, expect } from 'vitest'
import { createApp, ref } from 'vue'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import ArticleDetail from '@/chat/views/ArticleDetail.vue'
import * as wikiApi from '@/shared/api/wiki'
import ChatConversation from '@/chat/views/ChatConversation.vue'
import { useChatStore, loadAnonMessages } from '@/stores/chat'
import * as chatApi from '@/shared/api/chat'

const ui = vi.hoisted(() => ({ showDialog: vi.fn(), showFailToast: vi.fn() }))
vi.mock('@/shared/composables', async orig => ({
  ...await orig<typeof import('@/shared/composables')>(),
  useDsToast: () => ({ ...ui, showToast: vi.fn() }),
  useDsDialog: () => ui,
}))
vi.mock('@/chat/composables/useDepartments', () => ({
  useDepartments: () => ({
    departments: ref([]), selectedDepartmentId: ref(1),
    activeDepartment: ref({ name: '甲科' }), selectDepartment: vi.fn(),
  }),
}))

const frame = (name: string, data: unknown) => 'event: ' + name + '\ndata: ' + JSON.stringify(data) + '\n\n'
const crisis = frame('crisis', { answer: '模拟危机指引' })
const done = 'event: done\ndata: [DONE]\n\n'
const text = '结论乙[资料1]。结论丙[资料2]。'
const answer = frame('answer_replaced', { mode: 'replace', text })
const sources = ['22', '33'].map(id => ({
  article_id: id, article_version: 2, article_title: '来源' + id, content: '模拟依据',
}))
const result = frame('result', {
  turn_id: 't', user_message_id: 'u', assistant_message_id: 'a',
  result_code: 'ANSWERED', references: sources,
})

test.each([
  ['危机后断流', crisis, 'CRISIS'],
  ['危机完整结束', crisis + frame('result', { turn_id: 't', result_code: 'CRISIS', references: [] }) + done, 'CRISIS'],
  ['正文后断流', answer, ''],
  ['结果后断流', answer + result, ''],
  ['损坏结果', answer + 'event: result\ndata: {bad}\n\n' + done, ''],
  ['引用版本和编号一致', frame('references', sources) + answer + result + done, 'ANSWERED'],
])('%s', async (_, data, expected) => {
  sessionStorage.clear()
  vi.clearAllMocks()
  const reader = vi.spyOn(chatApi, 'openChatStream').mockResolvedValue(
    new Response(frame('conversation', { conversation_id: 'testconversation' }) + data),
  )
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/wiki/article/:id', name: 'wiki-article', component: ArticleDetail },
      { path: '/terms', component: {} },
      { path: '/privacy', component: {} },
      { path: '/chat/:id?', name: 'chat-conversation', component: ChatConversation },
    ],
  })
  await router.push({ name: 'chat-conversation', query: { q: '模拟问题' } })
  const root = document.createElement('div')
  const app = createApp(ChatConversation).use(createPinia()).use(router)
  app.mount(root)
  const store = useChatStore()
  try {
    if (expected === 'ANSWERED') {
      await vi.waitFor(() => expect(root.querySelectorAll('sup')).toHaveLength(2))
      expect(Array.from(root.querySelectorAll('sup'), chip => chip.dataset.citeArticle)).toEqual(['22', '33'])
      expect(store.messages.at(-1)?.content).toBe(text)
      const cached = loadAnonMessages('testconversation')
      expect(cached[0]?.content).toBe('模拟问题')
      expect(cached.at(-1)?.references).toEqual([])
      expect(JSON.stringify(sessionStorage)).not.toContain('结论乙')
      root.querySelector<HTMLElement>('.ref-card[data-article-id="33"]')!.click()
      await vi.waitFor(() => expect(router.currentRoute.value.fullPath).toBe('/wiki/article/33?version=2'))
      return
    }
    const isCrisis = expected === 'CRISIS'
    if (isCrisis) {
      await vi.waitFor(() => expect(ui.showDialog).toHaveBeenCalledTimes(1))
    } else {
      await vi.waitFor(() => expect(root.textContent).toContain('发送后将开始新对话'))
      expect(root.querySelector('textarea')!.value).toBe('模拟问题')
      expect(store.messages).toEqual([])
      expect(ui.showFailToast).not.toHaveBeenCalled()
    }
    expect(root.textContent?.includes('模拟危机指引')).toBe(isCrisis)
    expect(store.messages.filter(m => m.role === 'assistant')).toHaveLength(isCrisis ? 1 : 0)
    expect(loadAnonMessages('testconversation')).toEqual([])
    expect(JSON.stringify(sessionStorage)).not.toContain('模拟问题')
  } finally {
    app.unmount()
    reader.mockRestore()
  }
})

test.each([2, 3])('引用版本为 2，读取到版本 %i', async version => {
  vi.clearAllMocks()
  const detail = vi.spyOn(wikiApi, 'getArticleDetail').mockResolvedValue({
    id: 22, version, title: '模拟来源', content: '资料原文', applicable_population: '成人',
    summary: '', cover_url: '', department_id: 1, department_name: '甲科', view_count: 0,
    allow_reference: true, author_id: 1, author_name: '作者', published_at: null, created_at: '2026-01-01',
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/wiki/article/:id', component: ArticleDetail }],
  })
  await router.push('/wiki/article/22?version=2')
  const root = document.createElement('div')
  const app = createApp(ArticleDetail).use(router)
  app.mount(root)
  try {
    expect(detail).toHaveBeenCalledWith(22)
    if (version === 2) {
      await vi.waitFor(() => expect(root.textContent).toContain('资料原文'))
      expect(ui.showFailToast).not.toHaveBeenCalled()
    } else {
      await vi.waitFor(() => expect(root.querySelector('[role=alert]')?.textContent).toContain('引用的资料版本已变更，请重新提问'))
      expect(root.textContent).not.toContain('资料原文')
    }
  } finally {
    app.unmount()
    detail.mockRestore()
  }
})
