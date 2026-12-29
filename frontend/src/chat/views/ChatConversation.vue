<script setup lang="ts">
/**
 * ChatConversation 对话页 - AI-Native UI（消息渲染/反馈/流式展示已拆为组件）
 * 本文件只保留：路由与会话生命周期、SSE 编排、滚动、匿名本地快照。
 */
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { SquarePen } from '@lucide/vue'
import { citedRefs } from '@/shared/utils/citations'
import { useDepartments } from '@/chat/composables/useDepartments'
import { useSSEChat } from '@/chat/composables/useSSEChat'
import { useChatMode } from '@/chat/composables/useChatMode'
import { useMessageFeedback } from '@/chat/composables/useMessageFeedback'
import { useChatStore, loadAnonMessages, saveAnonSessionSnapshot } from '@/stores/chat'
import { getAnonSourceStatus } from '@/shared/api/chat'
import { isAuthenticated } from '@/shared/api/client'
import { DisclaimerFooter } from '@/shared/components'
import { useDsToast, useDsDialog } from '@/shared/composables'
import { type MessageFeedback } from '@/shared/constants/feedback'
import { type Message, type Reference, type SourceStatus } from '@/shared/types/chat'
import ChatHeader from '@/chat/components/ChatHeader.vue'
import ChatModeSwitcher from '@/chat/components/ChatModeSwitcher.vue'
import ChatInputBar from '@/chat/components/ChatInputBar.vue'
import ChatHistoryDrawer from '@/chat/components/ChatHistoryDrawer.vue'
import ChatMessage from '@/chat/components/ChatMessage.vue'
import ChatStreamingMessage from '@/chat/components/ChatStreamingMessage.vue'
import DeptPickerPopup from '@/chat/components/DeptPickerPopup.vue'
import KnowledgeBrowser from '@/chat/components/KnowledgeBrowser.vue'
import ReadingSuggestions from '@/chat/components/ReadingSuggestions.vue'

const router = useRouter()
const route = useRoute()
const chatStore = useChatStore()
const { showToast, showFailToast } = useDsToast()
const { showDialog, showConfirmDialog } = useDsDialog()

const messageListRef = ref<HTMLDivElement>()
const showHistory = ref(false)
const showDeptPicker = ref(false)
/** 本轮用户消息的本地乐观 ID：result 事件到达后替换为服务端权威 ID（反馈等操作据此定位真实消息） */
let pendingUserLocalId = ''

const { activeMode, setMode } = useChatMode()

const initialDepartmentId = Number(route.query.department ?? 0)
let questionTopic = chatStore.pendingQuestion ? chatStore.topic : null
const topicAnswerId = ref('')
const readingFor = ref('')
const topicMatched = ref(false)
// 问答必须聚焦具体责任科室：不提供"全部科室"。未指定时由科室列表的 is_default（公共科室）预选。
const { departments, selectedDepartmentId, activeDepartment, selectDepartment } = useDepartments({ initialDepartmentId, includeAll: false })

// SSE: sseOptions 为可变对象，route 变化时更新 conversationId
const sseOptions = { conversationId: (route.params.id as string) ?? '', selectedDeptId: selectedDepartmentId.value }
// 科室列表异步加载后会把默认选中改为具体科室（is_default）；同步给 SSE 选项，
// 保证新建会话携带的 selected_dept_id 与 UI 展示一致。
watch(selectedDepartmentId, (id) => { sseOptions.selectedDeptId = id })
const {
  isStreaming, currentContent, notices, crisis, error, errorCode, result, stage, aborted,
  conversationId: sseConversationId, sendQuestion, abort, dismissNotice,
} = useSSEChat(sseOptions)

const conversationId = computed(() => (route.params.id as string) ?? '')
const locked = computed(() => !!(conversationId.value || sseConversationId.value))
const draftKey = computed(() => 'conversation-' + conversationId.value)
const draft = computed({
  get: () => chatStore.drafts.get(draftKey.value) ?? '',
  set: (text: string) => chatStore.drafts.set(draftKey.value, text),
})
const sessionEnded = ref(false)
const startedAuthenticated = isAuthenticated.value
type ConversationState = SourceStatus | 'checking' | 'ended' | 'inactive'
const sourceState = ref<ConversationState>(conversationId.value ? 'checking' : 'valid')
const sourceNotice = computed(() => {
  switch (sourceState.value) {
    case 'expired':
      return { title: '参考资料已更新或失效', text: '为避免提供过时的健康信息，本次咨询已停止追问。请新建咨询，重新描述您的问题。' }
    case 'ended':
      return { title: '本次咨询已结束', text: '无法恢复原会话，请新建咨询。' }
    case 'inactive':
      return { title: '原科室知识库已不可用', text: '请选择其他科室并新建咨询。' }
    case 'valid':
    case 'checking':
      return null
    default:
      return { title: '暂时无法核验参考资料', text: '已暂停追问，请稍后重新核验。' }
  }
})

function blockedState(code?: string) {
  switch (code) {
    case 'CHAT_SOURCES_EXPIRED': return 'expired'
    case 'CHAT_SOURCES_UNAVAILABLE': return 'unavailable'
    case 'CHAT_SESSION_EXPIRED':
    case 'CHAT_CONVERSATION_NOT_FOUND': return 'ended'
    case 'CHAT_DEPT_NOT_ACCESSIBLE':
    case 'CHAT_DEPT_INACTIVE': return 'inactive'
  }
}

/** 后端 stage 事件 → 思考态状态文案；未知/尚未到达任一阶段时回退为"正在思考"。 */
const STAGE_LABELS: Record<string, string> = {
  understanding: '正在理解问题',
  retrieving: '正在检索知识',
  composing: '正在组织回答',
  reviewing: '正在核对内容',
}
const thinkingLabel = computed(() => STAGE_LABELS[stage.value] ?? '正在思考')

// 匿名用户（无 access token）：走 /api/public/chat/stream，上下文存服务端 Redis 12h，
// 前端无公开消息拉取/反馈端点——消息本地回显（sessionStorage），隐藏反馈入口，避免 401 与无效反馈。
const isAnon = computed(() => !isAuthenticated.value)
const { feedbackMap, canFeedback, syncFromMessages, submit: submitFeedback } = useMessageFeedback(isAnon)

/** 匿名会话：将当前消息列表持久化到 sessionStorage（key 绑定会话 id），刷新后回显 */
function persistAnonMessages() {
  if (!isAnon.value) return
  const convId = sseConversationId.value || conversationId.value
  if (convId) saveAnonSessionSnapshot(convId, chatStore.messages)
}

function openHistory() {
  showHistory.value = true
}

/** 向上加载更早消息；保持视口锚定（加载后按新增高度回补 scrollTop，避免跳到顶部） */
async function loadEarlier() {
  const convId = sseConversationId.value || conversationId.value
  if (!convId || chatStore.loading) return
  const el = messageListRef.value
  const prevHeight = el?.scrollHeight ?? 0
  try {
    await chatStore.loadEarlierMessages(convId)
  } catch (err) {
    if (conversationId.value !== convId) return
    const blocked = blockedState((err as { data?: { code?: string } }).data?.code)
    if (blocked) stopFollowUp(blocked)
    else showFailToast('加载更早消息失败，请稍后重试')
    return
  }
  nextTick(() => {
    if (el) el.scrollTop += el.scrollHeight - prevHeight
  })
}

function onHistorySelect(id: string) {
  router.push({ name: 'chat-conversation', params: { id } })
  showHistory.value = false
}

/** 新建对话：回到 /chat 首页（真正的全新对话入口）；流式中先中止并复位当前会话 */
function startNewChat(id = selectedDepartmentId.value) {
  if (isStreaming.value) {
    abort()
    currentContent.value = ''
  }
  showHistory.value = false
  chatStore.topic = null
  sseConversationId.value = ''
  sseOptions.conversationId = ''
  sseOptions.selectedDeptId = selectedDepartmentId.value
  // 作废在途的会话加载：否则加载态会残留（输入栏被永久禁用），且其响应回来会把旧会话历史写回
  chatStore.cancelConversationLoad()
  router.replace({ name: 'chat-home', query: { department: id } })
}

async function onDeptSelect(id: number) {
  if (id === selectedDepartmentId.value) return
  if (!locked.value) {
    selectDepartment(id)
    return
  }
  const name = departments.value.find(d => d.id === id)!.name
  try {
    await showConfirmDialog({
      title: '切换至' + name,
      message: '新对话不会带入原对话记录。当前未发送的文字会留在原对话中。',
      confirmButtonText: '开启新对话',
    })
  } catch (error) {
    if (error === 'cancel') return
    throw error
  }
  startNewChat(id)
}

/** 距底部小于该阈值视为"跟随中"，用户上滑回看时不强制拉回 */
const AUTO_FOLLOW_BOTTOM_PX = 80

function isNearBottom(): boolean {
  const el = messageListRef.value
  if (!el) return true
  return el.scrollHeight - el.scrollTop - el.clientHeight < AUTO_FOLLOW_BOTTOM_PX
}

/** force=true 用于用户自身操作（发送/切换会话），否则仅在已接近底部时跟随 */
function scrollToBottom(force = false) {
  if (!force && !isNearBottom()) return
  nextTick(() => {
    if (messageListRef.value) {
      messageListRef.value.scrollTop = messageListRef.value.scrollHeight
    }
  })
}

/** 与下一条消息同角色 → 收拢间距（分组呼吸感） */
function isGroupedWithNext(idx: number): boolean {
  const next = chatStore.messages[idx + 1]
  const cur = chatStore.messages[idx]
  if (!cur || !next) return false
  return cur.role === next.role
}

// 在途换版或核验中断时，立即撤下页面上未经重新核验的答案和引用。
function stopFollowUp(state: ConversationState) {
  sourceState.value = state
  chatStore.messages = chatStore.messages.filter(m => m.result_code !== 'ANSWERED')
}

function sendMessage(text: string) {
  // 会话历史未就位时禁止发送：否则消息会被追加到上一条会话的残列表，且新会话历史返回后被整体丢弃（P1）
  if (sourceState.value !== 'valid' || !text || isStreaming.value || chatStore.messagesLoading || sessionEnded.value) return
  if (isAnon.value && conversationId.value && !loadAnonMessages(conversationId.value).length) {
    stopFollowUp('ended')
    return
  }
  if (isAuthenticated.value !== startedAuthenticated) {
    showFailToast('咨询上下文已失效，请重新登录或新建咨询')
    return
  }

  chatStore.drafts.delete(draftKey.value)
  pendingUserLocalId = `local-${crypto.randomUUID()}`
  chatStore.addMessage({
    id: pendingUserLocalId,
    conversation_id: conversationId.value,
    role: 'user',
    content: text,
    result_code: null,
    references: [],
    created_at: new Date().toISOString(),
  })
  scrollToBottom(true)

  // SSE 流式发送；streaming 结束由 watch(isStreaming) 收尾
  sendQuestion(text)
}

async function copyMessage(content: string) {
  if (!navigator.clipboard) {
    showFailToast('当前浏览器不支持复制')
    return
  }
  try {
    await navigator.clipboard.writeText(content)
    showToast('已复制')
  } catch {
    showFailToast('复制失败')
  }
}

/** 跳转到文章详情页 */
function goToArticle(source: Reference) {
  router.push({ name: 'wiki-article', params: { id: source.article_id }, query: { version: String(source.article_version) } })
}

function onFeedback(msg: Message, value: MessageFeedback) {
  void submitFeedback(msg, value)
}

/** 打开已有会话：先恢复会话详情（含锁定科室）再拉取消息。
 * 科室必须恢复成会话锁定值——否则前端仍以默认「全部科室」展示，且后续请求携带错误科室会被
 * 后端以 CHAT_DEPT_LOCKED(409) 拒绝，历史会话无法续聊。
 *
 * P1 快速切换：从"开始加载"就分配代次（beginConversationLoad），详情、科室、消息共享同一代次。
 * 同代次内消息列表已被清空并进入加载态，历史就位前不允许发送。
 * A 的迟到详情/消息因代次过期被丢弃，不会覆盖 B 的 currentConversation / messages / 科室。 */
async function openConversation(id: string, jumpToBottom = false) {
  const epoch = chatStore.beginConversationLoad()
  sourceState.value = 'checking'
  try {
    if (isAnon.value) {
      chatStore.messages = loadAnonMessages(id)
      if (!chatStore.messages.length) {
        sourceState.value = 'ended'
        return
      }
      scrollToBottom(jumpToBottom)
      const status = await getAnonSourceStatus(id)
      if (chatStore.isCurrentLoad(epoch)) sourceState.value = status.source_status
      return
    }
    const conv = await chatStore.fetchConversation(id, epoch)
    if (!chatStore.isCurrentLoad(epoch)) return
    if (conv.locked_dept_id != null) selectDepartment(conv.locked_dept_id)
    sourceState.value = conv.source_status
    await chatStore.fetchMessages(id, epoch)
    if (!chatStore.isCurrentLoad(epoch)) return
    syncFromMessages(chatStore.messages)
    scrollToBottom(jumpToBottom)
  } catch (err) {
    if (!chatStore.isCurrentLoad(epoch)) return
    const blocked = blockedState((err as { data?: { code?: string } }).data?.code)
    if (sourceState.value !== 'expired') sourceState.value = blocked ?? 'unavailable'
    if (!blocked) showFailToast('加载会话失败，请稍后重试')
  } finally {
    chatStore.endConversationLoad(epoch)
  }
}

// Route 变化：中止旧流、更新 conversationId、重新加载会话
watch(conversationId, (newId) => {
  // SSE conversation 事件触发的路由同步：sseConversationId 已是最新，跳过避免中断流
  if (newId === sseConversationId.value) return
  questionTopic = null
  topicAnswerId.value = ''
  if (isStreaming.value) {
    abort()
    currentContent.value = ''
  }
  sessionEnded.value = false
  notices.value = []
  sseConversationId.value = newId
  sseOptions.conversationId = newId
  if (!newId) {
    sourceState.value = 'valid'
    chatStore.cancelConversationLoad()
    return
  }
  void openConversation(newId)
})

// 后端 conversation 事件下发新会话 ID → 更新路由（URL 反映真实会话，后续消息自动携带）
watch(sseConversationId, (id) => {
  if (id && id !== conversationId.value) {
    const pendingDraft = draft.value
    if (pendingDraft && !conversationId.value) {
      chatStore.drafts.set('conversation-' + id, pendingDraft)
      chatStore.drafts.delete(draftKey.value)
    }
    router.replace({ name: 'chat-conversation', params: { id }, query: {
      department: selectedDepartmentId.value || undefined,
      mode: activeMode.value === 'knowledge' ? 'knowledge' : undefined,
    } })
  }
})

// 固定危机指引独立展示，即使随后断流也不得撤销或写入匿名缓存。
watch(crisis, (event) => {
  if (!event || aborted.value) return
  if (isAnon.value) sessionEnded.value = true
  showDialog({ title: '心理援助', message: event.answer, confirmButtonText: '我已了解' })
  chatStore.addMessage({
    id: `local-assistant-${crypto.randomUUID()}`,
    conversation_id: sseConversationId.value,
    role: 'assistant',
    content: event.answer,
    result_code: 'CRISIS',
    references: [],
    created_at: new Date().toISOString(),
  })
  scrollToBottom(true)
}, { flush: 'sync' })

watch(isStreaming, (streaming, prev) => {
  if (!prev || streaming || crisis.value) return
  if (error.value || aborted.value) {
    const pending = chatStore.messages[chatStore.messages.length - 1]
    if (!pendingUserLocalId || pending?.id !== pendingUserLocalId) return
    const blocked = blockedState(errorCode.value)
    if (blocked || (isAnon.value && !conversationId.value)) {
      if (!draft.value) draft.value = pending.content
      chatStore.messages.pop()
      pendingUserLocalId = ''
      if (blocked) stopFollowUp(blocked)
    } else if (error.value) {
      showFailToast(error.value)
    }
    return
  }
  const res = result.value
  if (!res || !currentContent.value) return
  chatStore.addMessage({
    id: res.assistant_message_id,
    conversation_id: sseConversationId.value,
    role: 'assistant',
    content: currentContent.value,
    result_code: res.result_code,
    references: res.references,
    created_at: new Date().toISOString(),
  })
  if (res.result_code === 'REJECTED' &&
      ['no_knowledge', 'review_rejected', 'review_unavailable'].includes(res.reject_reason ?? '')) {
    readingFor.value = res.assistant_message_id
  }
  if (res.result_code === 'ANSWERED' && questionTopic && !topicAnswerId.value && chatStore.messages.length === 2) {
    topicAnswerId.value = res.assistant_message_id
    const { id, version } = questionTopic
    topicMatched.value = citedRefs(currentContent.value, res.references).some(source =>
      Number(source.article_id) === id && source.article_version === version)
  }
  chatStore.remapMessageId(pendingUserLocalId, res.user_message_id)
  pendingUserLocalId = ''
  // 长答案从首段读起，回看历史时不抢滚动位置。
  if (isNearBottom()) {
    nextTick(() => {
      messageListRef.value?.querySelector<HTMLElement>('.chat-row--ai:last-child')?.scrollIntoView({ block: 'start' })
    })
  }
  persistAnonMessages()
})

onMounted(async () => {
  const initialQuestion = chatStore.pendingQuestion || (route.query.q as string | undefined)
  chatStore.pendingQuestion = ''
  if (questionTopic) chatStore.topic = null
  if (conversationId.value) {
    await openConversation(conversationId.value, true)
    return
  }
  if (initialQuestion) {
    chatStore.messages = []
    if (route.query.q) await router.replace({ name: 'chat-conversation' })
    sendMessage(initialQuestion)
  }
})

onUnmounted(() => {
  if (isAnon.value) chatStore.messages = []
})
</script>

<template>
  <div class="care-shell care-conversation">
    <ChatHeader @open-history="openHistory">
      <template #left>
        <button class="care-icon" aria-label="新对话" @click="startNewChat()">
          <SquarePen :size="21" /><span class="care-label">新对话</span>
        </button>
      </template>
      <template #center>
        <ChatModeSwitcher :active-mode="activeMode" @update:mode="setMode" />
      </template>
    </ChatHeader>
    <main v-show="activeMode === 'chat'" ref="messageListRef" class="care-thread">
      <div class="flex flex-col">
        <!-- 向上分页：仅在还有更早记录时展示（匿名无公开拉取端点，不展示） -->
        <div v-if="!isAnon && chatStore.hasMoreMessages" class="load-earlier flex justify-center">
          <button
            type="button"
            class="load-earlier__btn ds-ghost-pill"
            :disabled="chatStore.loading"
            @click="loadEarlier"
          >
            {{ chatStore.loading ? '加载中…' : '加载更早消息' }}
          </button>
        </div>

        <ChatMessage
          v-for="(msg, idx) in chatStore.messages"
          :key="msg.id"
          :message="msg"
          :active="activeMode === 'chat'"
          :topic-match="msg.id === topicAnswerId ? topicMatched : undefined"
          :feedback="feedbackMap[msg.id]"
          :can-feedback="canFeedback(msg)"
          :grouped="isGroupedWithNext(idx)"
          @feedback="onFeedback(msg, $event)"
          @copy="copyMessage"
          @open-article="goToArticle"
        />

        <ReadingSuggestions
          v-if="readingFor && !isStreaming && sourceState === 'valid' && chatStore.messages[chatStore.messages.length - 1]?.id === readingFor && selectedDepartmentId"
          :department="selectedDepartmentId" :question="chatStore.messages[chatStore.messages.length - 2]?.content ?? ''"
          @browse="setMode('knowledge')"
        />

        <p v-if="isAnon && !conversationId && !isStreaming && !crisis && (error || aborted)" class="care-muted" role="status">
          {{ aborted ? '已停止生成' : error }}。请核对下方问题，发送后将开始新对话。
        </p>
        <ChatStreamingMessage v-if="isStreaming && !crisis" :label="thinkingLabel" />

      </div>
    </main>

    <!-- 知识库模式 -->
    <KnowledgeBrowser v-if="activeMode === 'knowledge'" embedded />

    <!-- 独立提示（紧急就医 / 超时）：不进入答案正文，可关闭 -->
    <div v-if="notices.length" class="chat-notice" role="status">
      <div
        v-for="(notice, idx) in notices"
        :key="`${notice.kind}-${idx}`"
        class="chat-notice__item"
        :class="`chat-notice__item--${notice.kind}`"
      >
        <span class="chat-notice__text">{{ notice.text }}</span>
        <button type="button" class="chat-notice__close" aria-label="关闭提示" @click="dismissNotice(idx)">×</button>
      </div>
    </div>

    <div v-if="activeMode === 'chat'" class="care-bottom">
      <section v-if="sourceNotice" class="care-source-notice" role="status">
        <strong>{{ sourceNotice.title }}</strong>
        <p>{{ sourceNotice.text }}</p>
        <button v-if="sourceState === 'unavailable'" type="button" class="ds-btn ds-btn--primary"
          @click="openConversation(conversationId, true)">重新核验</button>
        <button v-else type="button" class="ds-btn ds-btn--primary" @click="startNewChat()">新建咨询</button>
      </section>
      <p v-else-if="sourceState === 'checking'" class="care-muted" role="status">正在核验参考资料…</p>
      <ChatInputBar v-else :key="draftKey" v-model="draft"
        :department-name="activeDepartment?.name"
        :loading="isStreaming"
        :disabled="chatStore.messagesLoading || sessionEnded"
        placeholder="输入您的健康问题…"
        @send="sendMessage" @stop="abort" @open-dept-picker="showDeptPicker = true" />
      <DisclaimerFooter />
    </div>

    <!-- 历史抽屉 -->
    <ChatHistoryDrawer
      v-model:visible="showHistory"
      @select="onHistorySelect"
      @new-chat="startNewChat"
    />

    <!-- 科室选择弹窗 -->
    <DeptPickerPopup
      v-model:show="showDeptPicker"
      :departments="departments"
      :selected-id="selectedDepartmentId"
      :locked="locked"
      @select="onDeptSelect"
    />
  </div>
</template>
