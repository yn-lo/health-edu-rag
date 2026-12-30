import { useRouter } from 'vue-router'

/** 直接打开时浏览器历史可能只有空白页，优先使用站内路由记录。 */
export function usePageBack(fallback?: string) {
  const router = useRouter()

  function goBack() {
    if (window.history.state?.back || (!fallback && document.referrer.startsWith(window.location.origin + '/'))) {
      router.back()
    } else {
      const route = router.currentRoute.value
      router.replace(fallback ?? (route.query.doc ? route.path : '/'))
    }
  }

  return { goBack }
}
