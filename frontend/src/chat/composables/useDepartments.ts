import { computed, inject, provide, ref, watch, type InjectionKey } from 'vue'
import { baseApi, type Department } from '@/shared'
import { isAuthenticated } from '@/shared/api/client'

const ALL_DEPARTMENTS: Department = {
  id: 0,
  name: '全部科室',
  is_public: true,
  parent_id: null,
  is_active: true,
  created_at: '',
}

const departmentSource: InjectionKey<ReturnType<typeof createDepartmentSource>> = Symbol('departments')

function createDepartmentSource() {
  const list = ref<Department[]>()
  const failed = ref(false)
  let sequence = 0

  async function fetchDepartments() {
    const request = ++sequence
    list.value = undefined
    failed.value = false
    try {
      const data = await (isAuthenticated.value ? baseApi.listDepartments() : baseApi.listPublicDepartments())
      if (request === sequence) list.value = data
    } catch {
      if (request === sequence) failed.value = true
    }
  }

  // 登录失效后立即清除原列表，忽略上一身份的迟到响应。
  watch(isAuthenticated, fetchDepartments, { immediate: true, flush: 'sync' })
  return { list, failed, fetchDepartments }
}

export function useDepartments(mode: 'chat' | 'knowledge', initialDepartmentId: number) {
  // 嵌入式知识库复用当前问答页的请求。独立 /wiki 页自行加载。
  const source = inject(departmentSource, createDepartmentSource, true)
  if (mode === 'chat') provide(departmentSource, source)
  const { list, failed, fetchDepartments } = source
  const selectedDepartmentId = ref(initialDepartmentId)
  const departments = computed(() => {
    const data = list.value ?? []
    return mode === 'chat'
      ? data.filter(d => d.is_public)
      : [ALL_DEPARTMENTS, ...data.filter(d => d.is_active)]
  })
  const departmentError = computed(() => failed.value || (list.value !== undefined && !departments.value.length))

  watch(departments, items => {
    if (!list.value || items.some(d => d.id === selectedDepartmentId.value)) return
    // 问答优先使用默认责任科室，浏览允许回到全部科室。
    const fallback = mode === 'chat' ? items.find(d => d.is_default) ?? items[0] : ALL_DEPARTMENTS
    selectedDepartmentId.value = fallback?.id ?? 0
  }, { immediate: true })

  const activeDepartment = computed(() =>
    departments.value.find(d => d.id === selectedDepartmentId.value) ?? departments.value[0])
  return { departments, departmentError, selectedDepartmentId, activeDepartment, fetchDepartments }
}
