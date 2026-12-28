<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { ArrowDown, ArrowUp, Building2, Plus, Trash2 } from '@lucide/vue'
import { baseApi, configApi, errmsg, useDsDialog, useDsToast } from '@/shared'
import { DsSwitchRow } from '@/shared/components'
import { QUESTION_ICONS } from '@/shared/constants/homeQuestions'
import { SUPER_ADMIN_ROLE } from '@/shared/constants/roles'
import type { Department, HomeQuestion, HomeQuestionsConfig } from '@/shared'
import SettingsPage from '@/staff/components/SettingsPage.vue'
import { useAuthStore } from '@/stores/auth'

const MAX_QUESTIONS = 3
const MAX_LENGTH = 30
const { user } = useAuthStore()
const isSuper = user?.role === SUPER_ADMIN_ROLE
const departmentId = ref(isSuper ? null : user?.dept_id)
const departments = ref<Department[]>()
const { showFailToast, showSuccessToast } = useDsToast()
const { showConfirmDialog, dialogState } = useDsDialog()
const loading = ref(true)
const saving = ref(false)
const saved = ref<HomeQuestionsConfig>()
const inherit = ref(false)
const items = ref<HomeQuestion[]>([])
const scope = computed(() => departmentId.value === null ? '全院默认'
  : departments.value?.find(d => d.id === departmentId.value)?.name)
const enabled = computed(() => items.value.filter(i => i.enabled).length)
const dirty = computed(() => saved.value && (inherit.value !== saved.value.inherited ||
  (!inherit.value && JSON.stringify(items.value) !== JSON.stringify(saved.value.items))))
const error = computed(() => {
  if (inherit.value) return ''
  const texts = items.value.map(item => item.text.trim())
  if (texts.includes('')) return '请填写问题内容，或删除空白条目'
  if (new Set(texts).size !== texts.length) return '问题内容不能重复'
  return ''
})

function apply(config: HomeQuestionsConfig) {
  saved.value = config
  inherit.value = config.inherited
  items.value = config.items.map(item => ({ ...item }))
}

async function load() {
  loading.value = true
  saved.value = undefined
  try {
    departments.value ??= await baseApi.listPublicDepartments()
    if (departmentId.value === undefined || !scope.value) {
      showFailToast('当前科室未开放患者问答')
      return
    }
    apply(await configApi.getHomeQuestions(departmentId.value))
  } catch (e) {
    showFailToast(errmsg(e, '读取推荐问题失败'))
  } finally {
    loading.value = false
  }
}

async function canLeave() {
  if (saving.value || dialogState.value.visible) return false
  if (!dirty.value) return true
  try {
    await showConfirmDialog({
      title: '放弃未保存的修改？', message: '离开后将丢失本次修改。',
      confirmButtonText: '放弃修改', cancelButtonText: '继续编辑', danger: true,
    })
    return true
  } catch (e) {
    if (e === 'cancel') return false
    throw e
  }
}

async function switchScope(event: Event) {
  const select = event.target as HTMLSelectElement
  const next = select.value ? Number(select.value) : null
  select.value = String(departmentId.value ?? '')
  if (!await canLeave()) return
  departmentId.value = next
  await load()
}

function move(index: number, offset: number) {
  items.value.splice(index + offset, 0, ...items.value.splice(index, 1))
}

async function save() {
  if (saving.value || !dirty.value || error.value || departmentId.value === undefined) return
  saving.value = true
  try {
    await showConfirmDialog({
      title: '保存' + scope.value + '推荐问题？',
      message: inherit.value ? '将删除本科室的独立设置，之后跟随全院更新。'
        : enabled.value ? '患者进入问答首页时将看到 ' + enabled.value + ' 条推荐问题。' : '患者进入问答首页时将不显示推荐问题。',
      confirmButtonText: '确认保存',
    })
    apply(await configApi.updateHomeQuestions(departmentId.value, inherit.value ? { inherit: true } : { items: items.value }))
    showSuccessToast('推荐问题已保存')
  } catch (e) {
    if (e !== 'cancel') showFailToast(errmsg(e, '保存失败'))
  } finally {
    saving.value = false
  }
}

onMounted(load)
onBeforeRouteLeave(canLeave)
</script>

<template>
  <SettingsPage title="首页推荐问题" :loading="loading" :loaded="!!saved" :saving="saving"
    :disabled="!dirty || !!error" :updated-at="saved?.updated_at ?? ''" @retry="load" @save="save">
    <fieldset v-if="saved" class="min-w-0" :disabled="saving">
      <section class="staff-panel p-4">
        <label class="flex items-center gap-3">
          <span class="staff-icon"><Building2 :size="19" /></span>
          <span class="shrink-0">设置范围</span>
          <select v-if="isSuper" :value="departmentId ?? ''" class="ds-input flex-1" aria-label="设置范围" @change="switchScope">
            <option value="">全院默认</option>
            <option v-for="d in departments" :key="d.id" :value="d.id">{{ d.name }}</option>
          </select>
          <strong v-else class="ml-auto truncate">{{ scope }}</strong>
        </label>
        <p v-if="departmentId === null" class="staff-meta">未单独设置的科室会使用这组问题。</p>
        <DsSwitchRow v-else v-model="inherit" class="mt-4" label="使用全院设置"
          :hint="inherit ? '关闭后可单独编辑本科室的问题。' : '全部停用可隐藏本科室的推荐问题。'" />
      </section>
      <section v-if="inherit" class="mt-5">
        <template v-if="saved.inherited">
          <h2>全院推荐问题</h2>
          <div v-if="saved.items.length" class="staff-panel">
            <div v-for="item in saved.items" :key="item.text" class="staff-row wrap-anywhere">
              <span class="staff-icon"><component :is="QUESTION_ICONS[item.icon].icon" :size="18" /></span>{{ item.text }}
            </div>
          </div>
          <p v-else class="staff-meta">全院暂未启用推荐问题</p>
        </template>
        <p v-else class="staff-summary">保存后将移除本科室的独立设置，恢复使用全院推荐问题。</p>
      </section>
      <section v-else class="mt-5">
        <div class="staff-line mb-2">
          <h2>推荐问题</h2>
          <span>已启用 {{ enabled }} 条 · 最多 {{ MAX_QUESTIONS }} 条</span>
        </div>
        <p class="staff-meta mb-3">请选择院内资料能解答的问题，每条最多 {{ MAX_LENGTH }} 字。</p>
        <article v-for="(item, index) in items" :key="index" class="staff-panel px-3 pb-3 mb-3">
          <div class="staff-line">
            <DsSwitchRow v-model="item.enabled" :label="'问题 ' + (index + 1)" />
            <div class="flex">
              <button class="staff-link w-11" :aria-label="'上移问题 ' + (index + 1)" :disabled="index === 0" @click="move(index, -1)"><ArrowUp :size="18" /></button>
              <button class="staff-link w-11" :aria-label="'下移问题 ' + (index + 1)" :disabled="index === items.length - 1" @click="move(index, 1)"><ArrowDown :size="18" /></button>
              <button class="staff-link staff-urgent w-11" :aria-label="'删除问题 ' + (index + 1)" @click="items.splice(index, 1)"><Trash2 :size="18" /></button>
            </div>
          </div>
          <input v-model="item.text" class="ds-input" :aria-label="'问题 ' + (index + 1) + ' 内容'" :maxlength="MAX_LENGTH" placeholder="输入推荐问题">
          <div class="flex justify-between mt-2" role="group" :aria-label="'问题 ' + (index + 1) + ' 图标'">
            <button v-for="(choice, key) in QUESTION_ICONS" :key="key" :aria-pressed="item.icon === key"
              class="flex size-11 flex-col items-center justify-center gap-1 rounded-xl text-body-xs"
              :class="item.icon === key ? 'bg-brand-light text-brand-text font-semibold' : 'text-text-tertiary'"
              @click="item.icon = key">
              <component :is="choice.icon" :size="18" />{{ choice.label }}
            </button>
          </div>
        </article>
        <button v-if="items.length < MAX_QUESTIONS" class="ds-btn ds-btn--secondary w-full"
          @click="items.push({ text: '', icon: 'message', enabled: true })"><Plus :size="18" />添加问题</button>
        <p v-if="error" role="alert" class="staff-urgent mt-2">{{ error }}</p>
        <p v-else-if="!enabled" class="staff-meta">保存后首页将不显示推荐问题。</p>
      </section>
    </fieldset>
  </SettingsPage>
</template>
