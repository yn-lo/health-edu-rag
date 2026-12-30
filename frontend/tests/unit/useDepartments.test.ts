import { createApp, nextTick } from 'vue'
import { expect, test, vi } from 'vitest'
import { useDepartments } from '@/chat/composables/useDepartments'
import * as base from '@/shared/api/base'
import { clearTokens, setTokens } from '@/shared/api/client'
import type { Department } from '@/shared'

test('登录失效后清除原科室，迟到的登录态响应不能覆盖访客列表', async () => {
  const shared = { id: 1, name: '全科', is_public: true, is_active: true, parent_id: null, created_at: '' }
  const internal = { ...shared, id: 2, name: '内部科室', is_public: false }
  let finish!: (data: Department[]) => void
  const pending = new Promise<Department[]>(resolve => { finish = resolve })
  vi.spyOn(base, 'listDepartments').mockResolvedValueOnce([internal]).mockReturnValueOnce(pending)
  vi.spyOn(base, 'listPublicDepartments').mockResolvedValue([shared])
  setTokens('access', 'refresh')
  let state!: ReturnType<typeof useDepartments>
  const app = createApp({
    setup() {
      state = useDepartments('knowledge', internal.id)
      return () => null
    },
  })
  app.mount(document.createElement('div'))
  const ids = () => state.departments.value.map(d => d.id)
  try {
    await vi.waitFor(() => expect(ids()).toEqual([0, 2]))
    const retry = state.fetchDepartments()
    clearTokens()
    await vi.waitFor(() => expect(ids()).toEqual([0, 1]))
    finish([internal])
    await retry
    await nextTick()
    expect(ids()).toEqual([0, 1])
    expect(state.selectedDepartmentId.value).toBe(0)
    expect(state.departmentError.value).toBe(false)
  } finally {
    app.unmount()
    clearTokens()
    vi.restoreAllMocks()
  }
})
