import { createApp, effectScope } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import { expect, test } from 'vitest'
import KnowledgeListItem from '@/chat/components/KnowledgeListItem.vue'
import { useReadingList } from '@/chat/composables/useReadingList'
import { clearTokens, setUserStored } from '@/shared/api/client'
import { PATIENT_ROLES } from '@/shared/constants/roles'
import type { ArticlePublic } from '@/shared'

test('知识列表按纯文本展示摘要中的符号，与文章详情一致', async () => {
  const article: ArticlePublic = {
    id: 1, title: '门诊指南', summary: 'A & B 两个窗口，等候人数 < 3 时可就近取号。', cover_url: '',
    department_id: 1, department_name: '全科医学科', view_count: 0, version: 1,
    allow_reference: true, featured_rank: 0, published_at: null, created_at: '2026-01-01',
  }
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/wiki/article/:id', name: 'wiki-article', component: KnowledgeListItem }],
  })
  await router.push('/wiki/article/1')
  const root = document.createElement('div')
  const app = createApp(KnowledgeListItem, { article }).use(router)
  app.mount(root)
  const summary = root.querySelector('p')?.textContent
  app.unmount()
  expect(summary).toBe(article.summary)
})

test('同账号另一标签页的收藏与点赞不会被当前操作覆盖', () => {
  setUserStored({
    id: 1, username: 'reader', role: PATIENT_ROLES[0], phone: '', date_of_birth: null,
    gender: '', emergency_contact: '', emergency_phone: '', dept_id: 0,
  })
  const scope = effectScope()
  const key = 'hn_reading_list:1'
  try {
    const { list, bookmark } = scope.run(useReadingList)!
    const first = { id: 1, title: '预约', department_name: '全科医学科' }
    const second = { ...first, id: 2, title: '就诊' }
    localStorage.setItem(key, JSON.stringify({ bookmarks: [first], likes: [1] }))
    window.dispatchEvent(new StorageEvent('storage', { key }))
    bookmark(second)
    expect(list.value).toEqual({ bookmarks: [second, first], likes: [1] })
  } finally {
    scope.stop()
    localStorage.removeItem(key)
    clearTokens()
  }
})
