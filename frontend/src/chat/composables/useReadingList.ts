import { onScopeDispose, ref } from 'vue'
import { getUserStored } from '@/shared/api/client'
import { useDsToast } from '@/shared/composables'
import type { ArticleDetail } from '@/shared'

type Bookmark = Pick<ArticleDetail, 'id' | 'title' | 'department_name'>
interface ReadingList {
  bookmarks: Bookmark[]
  likes: number[]
}

// 仅保存主动标记的条目，不保存正文。访客关闭标签页即清空。
export function useReadingList() {
  const owner = getUserStored()?.id
  const key = 'hn_reading_list:' + (owner ?? 'guest')
  const { showFailToast, showToast } = useDsToast()
  const storage = () => owner ? localStorage : sessionStorage

  function read(): ReadingList {
    try {
      const raw = storage().getItem(key)
      if (raw) {
        const saved = JSON.parse(raw)
        if (!Array.isArray(saved?.bookmarks) || !Array.isArray(saved.likes)) throw new TypeError('阅读记录格式错误')
        return saved
      }
    } catch (error) {
      if (!(error instanceof SyntaxError || error instanceof TypeError || error instanceof DOMException)) throw error
      showFailToast('无法读取本机收藏和点赞')
    }
    return { bookmarks: [], likes: [] }
  }

  const list = ref(read())
  if (owner) {
    const sync = (event: StorageEvent) => {
      if (event.key === key || event.key === null) list.value = read()
    }
    window.addEventListener('storage', sync)
    onScopeDispose(() => window.removeEventListener('storage', sync))
  }

  function save(next: ReadingList, message: string) {
    try {
      storage().setItem(key, JSON.stringify(next))
      list.value = next
      showToast(message)
    } catch (error) {
      if (!(error instanceof DOMException)) throw error
      showFailToast('本机存储不可用，未保存')
    }
  }

  function bookmark({ id, title, department_name }: Bookmark) {
    const rest = list.value.bookmarks.filter(item => item.id !== id)
    const added = rest.length === list.value.bookmarks.length
    if (added) rest.unshift({ id, title, department_name })
    save({ ...list.value, bookmarks: rest }, added ? (owner ? '已收藏到本机' : '已收藏，关闭此标签页后清空') : '已取消收藏')
  }

  function like(id: number) {
    const likes = list.value.likes.filter(item => item !== id)
    const added = likes.length === list.value.likes.length
    if (added) likes.push(id)
    save({ ...list.value, likes }, added ? '已在本机点赞' : '已取消点赞')
  }

  return { list, bookmark, like, owner }
}
