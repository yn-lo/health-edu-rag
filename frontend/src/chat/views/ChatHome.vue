<script setup lang="ts">
import { computed, defineAsyncComponent, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { X } from '@lucide/vue'
import { configApi, type HomeQuestion } from '@/shared'
import { QUESTION_ICONS } from '@/shared/constants/homeQuestions'
import { useChatStore } from '@/stores/chat'
import { useDepartments } from '@/chat/composables/useDepartments'
import { useChatMode } from '@/chat/composables/useChatMode'
import { DisclaimerFooter } from '@/shared/components'
import ChatHeader from '@/chat/components/ChatHeader.vue'
import ChatModeSwitcher from '@/chat/components/ChatModeSwitcher.vue'
import ChatInputBar from '@/chat/components/ChatInputBar.vue'
import ChatHistoryDrawer from '@/chat/components/ChatHistoryDrawer.vue'
import DeptPickerPopup from '@/chat/components/DeptPickerPopup.vue'

const KnowledgeList = defineAsyncComponent(() => import('./KnowledgeList.vue'))
const router = useRouter()
const route = useRoute()
const chat = useChatStore()
const { departments, selectedDepartmentId, activeDepartment, selectDepartment, fetchDepartments, departmentError } = useDepartments({
  initialDepartmentId: chat.topic?.department_id ?? Number(route.query.department ?? 0), includeAll: false,
})
const showHistory = ref(false)
const showDeptPicker = ref(false)
const bar = ref<InstanceType<typeof ChatInputBar>>()
const { activeMode, setMode } = useChatMode()
const draftKey = computed(() => chat.topic ? 'article-' + chat.topic.id : 'home')
const draft = computed({
  get: () => chat.drafts.get(draftKey.value) ?? '',
  set: (text: string) => chat.drafts.set(draftKey.value, text),
})
const topicPrefix = computed(() => chat.topic ? '关于《' + chat.topic.title + '》（第' + chat.topic.version + '版），' : '')
const examples = ref<HomeQuestion[]>([])
const questionsFailed = ref(false)
const retryQuestions = ref(0)

watch([() => activeMode.value === 'chat' && !chat.topic ? activeDepartment.value?.id : undefined, retryQuestions],
  async ([departmentId], _, onCleanup) => {
    examples.value = []
    questionsFailed.value = false
    if (!departmentId) return
    let current = true
    onCleanup(() => { current = false })
    try {
      const items = await configApi.getPublicHomeQuestions(departmentId)
      if (current) examples.value = items
    } catch {
      if (current) questionsFailed.value = true
    }
  }, { immediate: true })

function chooseDepartment(id: number) {
  if (id === selectedDepartmentId.value) return
  selectDepartment(id)
  router.replace({ query: { ...route.query, department: id } })
}

function sendMessage(text: string) {
  chat.pendingQuestion = topicPrefix.value + text
  chat.drafts.delete(draftKey.value)
  router.push({ name: 'chat-conversation', query: { department: selectedDepartmentId.value } })
}

function reset() {
  showHistory.value = false
  chat.topic = null
  setMode('chat')
  bar.value?.focus()
}
</script>

<template>
  <div class="care-shell">
    <ChatHeader @open-history="showHistory = true">
      <template #center>
        <ChatModeSwitcher :active-mode="activeMode" @update:mode="setMode" />
      </template>
    </ChatHeader>
    <template v-if="activeMode === 'chat'">
      <main class="care-home">
        <section class="care-welcome">
          <div class="care-orb" aria-hidden="true">
            <span v-for="n in 5" :key="n" />
          </div>
          <h1>你好，<br>今天想了解什么？</h1>
        </section>
        <div v-if="chat.topic" class="care-topic">
          <div><b>{{ chat.topic.title }}</b>
            <small>随问题发送文章标题和第 {{ chat.topic.version }} 版信息，回答也可能引用其他院内资料。</small>
          </div>
          <button class="care-icon" aria-label="取消关联文章" @click="chat.topic = null"><X :size="19" /></button>
        </div>
        <button v-else-if="!draft && questionsFailed" class="care-link" @click="retryQuestions++">推荐问题加载失败，点击重试</button>
        <div v-else-if="!draft && examples.length" class="care-examples">
          <span class="care-label">点选问题，确认后发送</span>
          <button v-for="item in examples" :key="item.text" @click="draft = item.text; bar?.focus()">
            <component :is="QUESTION_ICONS[item.icon].icon" :size="17" />{{ item.text }}
          </button>
        </div>
      </main>
      <div class="care-bottom">
        <button v-if="departmentError" class="care-link" @click="fetchDepartments">科室加载失败，点击重试</button>
        <ChatInputBar ref="bar" v-model="draft" home :limit="2000 - topicPrefix.length"
          :department-name="activeDepartment?.name" :disabled="!activeDepartment"
          :placeholder="chat.topic ? '想了解文章里的哪些内容？' : '输入你的健康问题…'"
          @send="sendMessage" @open-dept-picker="showDeptPicker = true" />
        <DisclaimerFooter />
      </div>
    </template>
    <KnowledgeList v-else embedded />
    <ChatHistoryDrawer v-model:visible="showHistory"
      @select="id => router.push({ name: 'chat-conversation', params: { id } })" @new-chat="reset" />
    <DeptPickerPopup v-model:show="showDeptPicker" :departments="departments" :selected-id="selectedDepartmentId" @select="chooseDepartment" />
  </div>
</template>
