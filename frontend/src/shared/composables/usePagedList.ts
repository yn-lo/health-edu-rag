/**
 * usePagedList — 分页列表加载
 * SafetyRuleConfig / SensitiveWordConfig / PromptTemplateConfig / AuditLogConfig
 * 的 load() 尾部 + onFilterChange() 重复（jscpd clone），提取为共享 composable
 */
import { ref, watch, type Ref } from 'vue'
import { useDsToast } from './useDsToast'
import { errmsg } from '@/shared/api/client'

interface PagedResult<T> {
  items: T[]
  total: number
}

const SEARCH_DELAY_MS = 300

type UsePagedListOptions<T> = {
  /** 每页条数 */
  pageSize: number
  /** 实际取数逻辑（接收分页参数，返回 items/total） */
  fetcher: (params: { page: number; page_size: number }) => Promise<PagedResult<T>>
  /** 加载失败回调；缺省时自动弹出失败 toast（'加载失败'） */
  onError?: (e: unknown) => void
  /** 搜索词变化时回到首页并防抖加载。默认由服务端搜索，未提供搜索接口的列表传入 match。 */
  search?: Ref<string>
  match?: (item: T, query: string) => boolean
}

export function usePagedList<T>(options: UsePagedListOptions<T>) {
  const items = ref<T[]>([])
  let sequence = 0
  const failed = ref(false)
  const loading = ref(false)
  const page = ref(1)
  const total = ref(0)
  const { pageSize } = options
  const { showFailToast } = useDsToast()
  const handleError = options.onError ?? ((e: unknown) => showFailToast(errmsg(e, '加载失败')))

  async function load(): Promise<void> {
    const request = ++sequence
    failed.value = false
    loading.value = true
    try {
      const query = options.search?.value.trim().toLowerCase()
      if (options.match && query) {
        // 仅在输入关键词时逐页查找。全部完成后再展示，避免误报无匹配。
        const matches: T[] = []
        let expected: number | undefined
        for (let index = 1; ; index++) {
          const result = await options.fetcher({ page: index, page_size: pageSize })
          if (request !== sequence) return
          expected ??= result.total
          const remaining = expected - (index - 1) * pageSize
          if (expected !== result.total || result.items.length !== Math.min(pageSize, remaining)) {
            throw new Error('列表已变化，请重新搜索')
          }
          for (const item of result.items) {
            if (options.match(item, query)) matches.push(item)
          }
          if (remaining <= pageSize) break
        }
        total.value = matches.length
        page.value = Math.min(page.value, Math.max(1, Math.ceil(matches.length / pageSize)))
        items.value = matches.slice((page.value - 1) * pageSize, page.value * pageSize)
        return
      }
      const res = await options.fetcher({ page: page.value, page_size: pageSize })
      if (request !== sequence) return
      const last = Math.max(1, Math.ceil(res.total / pageSize))
      if (page.value > last) {
        page.value = last
        await load()
        return
      }
      items.value = res.items
      total.value = res.total
    } catch (e) {
      if (request !== sequence) return
      failed.value = true
      handleError(e)
    } finally {
      if (request === sequence) loading.value = false
    }
  }

  /** 筛选条件变化：回到第一页并刷新 */
  function onFilterChange() {
    page.value = 1
    return load()
  }

  if (options.search) {
    watch(options.search, (_, __, cleanup) => {
      const pending = ++sequence
      page.value = 1
      loading.value = true
      failed.value = false
      const timer = setTimeout(() => {
        if (pending === sequence) void load()
      }, SEARCH_DELAY_MS)
      cleanup(() => clearTimeout(timer))
    }, { flush: 'sync' })
  }

  return { items, failed, loading, page, pageSize, total, load, onFilterChange }
}
