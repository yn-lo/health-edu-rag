/**
 * usePagedList 单元测试
 * 覆盖：初始状态、load 填充、失败回调、onFilterChange 重置分页
 * 背景：4 个配置 CRUD 页（SafetyRule/SensitiveWord/PromptTemplate/AuditLog）的
 *       load() 尾部 + onFilterChange() 重复（jscpd clone），提取为共享 composable
 */
import { ref } from 'vue'
import { describe, it, expect, vi } from 'vitest'
import { usePagedList } from '@/shared/composables/usePagedList'
import { useDsToast } from '@/shared/composables/useDsToast'

const fetcher = () => Promise.resolve({ items: [{ id: 1 }], total: 1 })

describe('usePagedList', () => {
  it('初始状态：空列表、loading=false、page=1、total=0', () => {
    const { items, loading, page, total } = usePagedList({ pageSize: 50, fetcher })
    expect(items.value).toEqual([])
    expect(loading.value).toBe(false)
    expect(page.value).toBe(1)
    expect(total.value).toBe(0)
  })

  it('load() 以 {page, page_size} 调用 fetcher 并填充 items/total', async () => {
    const f = vi.fn(fetcher)
    const { items, total, load } = usePagedList({ pageSize: 50, fetcher: f })
    await load()
    expect(f).toHaveBeenCalledWith({ page: 1, page_size: 50 })
    expect(items.value).toEqual([{ id: 1 }])
    expect(total.value).toBe(1)
  })

  it('load() 失败时调用 onError 且 loading 复位', async () => {
    const onError = vi.fn()
    const { loading, load } = usePagedList({
      pageSize: 50,
      fetcher: () => Promise.reject(new Error('boom')),
      onError,
    })
    await load()
    expect(onError).toHaveBeenCalledTimes(1)
    expect(loading.value).toBe(false)
  })

  it('未传 onError 时默认弹出失败 toast（加载失败）', async () => {
    const { toastState } = useDsToast()
    const { load } = usePagedList({
      pageSize: 50,
      fetcher: () => Promise.reject(new Error('boom')),
    })
    await load()
    expect(toastState.value).toMatchObject({ visible: true, type: 'fail', message: 'boom' })
  })

  it('onFilterChange() 将 page 重置为 1 并重新加载', async () => {
    const f = vi.fn(fetcher)
    const { page, onFilterChange } = usePagedList({ pageSize: 50, fetcher: f })
    page.value = 3
    await onFilterChange()
    expect(page.value).toBe(1)
    expect(f).toHaveBeenCalledWith({ page: 1, page_size: 50 })
  })

  it('慢请求失败不会覆盖较新的筛选结果', async () => {
    let rejectOlder!: (error: Error) => void
    const old = new Promise<Awaited<ReturnType<typeof fetcher>>>((_, reject) => { rejectOlder = reject })
    const onError = vi.fn()
    const { items, failed, loading, load, onFilterChange } = usePagedList({
      pageSize: 20, fetcher: vi.fn(fetcher).mockReturnValueOnce(old), onError,
    })
    const first = load()
    await onFilterChange()
    rejectOlder(new Error('早先的请求失败'))
    await first
    expect(items.value).toEqual([{ id: 1 }])
    expect(failed.value).toBe(false)
    expect(loading.value).toBe(false)
    expect(onError).not.toHaveBeenCalled()
  })

  it('处理完末页最后一条后重新读取有效页', async () => {
    const list = vi.fn(fetcher).mockResolvedValueOnce({ items: [], total: 1 })
    const { items, page, load } = usePagedList({ pageSize: 1, fetcher: list })
    page.value = 2
    await load()
    expect(page.value).toBe(1)
    expect(list).toHaveBeenLastCalledWith({ page: 1, page_size: 1 })
    expect(items.value).toEqual([{ id: 1 }])
  })
})

describe('跨页搜索', () => {
  it('后续页的匹配项参与分页和计数，清空搜索后只请求所选页', async () => {
    const search = ref(' KEY ')
    const list = vi.fn(async ({ page }: { page: number }) => ({
      items: page === 1 ? ['one', 'two'] : ['key'],
      total: 3,
    }))
    const result = usePagedList<string>({
      pageSize: 2, fetcher: list, search, match: (s, q) => s.includes(q),
    })
    await result.load()
    expect(result.items.value).toEqual(['key'])
    expect(result.total.value).toBe(1)
    expect(list).toHaveBeenCalledTimes(2)
    search.value = ''
    await result.load()
    expect(result.items.value).toEqual(['one', 'two'])
    expect(result.total.value).toBe(3)
    expect(list).toHaveBeenCalledTimes(3)
  })

  it('改词后不再继续翻旧列表，也不覆盖新结果', async () => {
    const search = ref('旧')
    let finish!: (data: { items: string[]; total: number }) => void
    const first = new Promise<{ items: string[]; total: number }>(resolve => { finish = resolve })
    const list = vi.fn(async () => ({ items: ['新'], total: 1 })).mockReturnValueOnce(first)
    const result = usePagedList<string>({
      pageSize: 1, fetcher: list, search, match: (s, q) => s.includes(q),
    })
    const old = result.load()
    search.value = '新'
    await result.load()
    finish({ items: ['旧'], total: 3 })
    await old
    expect(list).toHaveBeenCalledTimes(2)
    expect(result.items.value).toEqual(['新'])
    expect(result.total.value).toBe(1)
  })

  it.each(['失败', '数量变化'])('后续页%s时不能把局部结果当成完整结果', async scenario => {
    const onError = vi.fn()
    const result = usePagedList<string>({
      pageSize: 1, search: ref('key'), match: () => true, onError,
      fetcher: async ({ page }) => {
        if (page === 1) return { items: ['key'], total: 2 }
        if (scenario === '失败') throw new Error('第二页读取失败')
        return { items: ['key'], total: 3 }
      },
    })
    await result.load()
    expect(result.items.value).toEqual([])
    expect(result.failed.value).toBe(true)
    expect(onError).toHaveBeenCalledOnce()
  })
})
