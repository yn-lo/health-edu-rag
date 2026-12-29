import { onUnmounted, ref, shallowRef } from 'vue'
import { openChatStream, type ChatStreamRequest } from '@/shared/api/chat'
import { type NoticeKind, type Reference, type SSEEvent, type TurnResult } from '@/shared/types/chat'
import { getAccessToken } from '@/shared/api/client'
import { parseSSELine } from './sseParse'

interface UseSSEChatOptions {
  conversationId: string
  selectedDeptId?: number
}

// 只有本轮完整、可追溯的终态可以展示。危机和急症固定提示独立于正文。
function validResult(turn: TurnResult, text: string, hasCrisis: boolean) {
  const refs = turn.references
  if (typeof turn.turn_id !== 'string' || !turn.turn_id.trim() || !Array.isArray(refs)) return false
  if (hasCrisis) return turn.result_code === 'CRISIS' && !text && refs.length === 0
  if (!text.trim() || typeof turn.user_message_id !== 'string' || !turn.user_message_id ||
    typeof turn.assistant_message_id !== 'string' || !turn.assistant_message_id) return false
  if (turn.result_code !== 'ANSWERED') {
    return ['REJECTED', 'INTERCEPTED', 'CLARIFY'].includes(turn.result_code) && refs.length === 0 && !text.includes('[资料')
  }
  const markers = Array.from(text.matchAll(/\[资料(\d+)\]/g), m => m[1])
  const numbers = Array.from(new Set(markers))
  return refs.length > 0 && markers.length === text.split('[资料').length - 1 &&
    numbers.length === refs.length && new Set(refs.map(r => r.article_id)).size === refs.length &&
    refs.every((r, i) => numbers[i] === String(i + 1) &&
      typeof r.article_id === 'string' && /^[1-9]\d*$/.test(r.article_id) &&
      Number.isSafeInteger(r.article_version) && r.article_version > 0 &&
      typeof r.article_title === 'string' && r.article_title.trim() &&
      typeof r.content === 'string' && r.content.trim())
}

/** 最大重连次数（仅限连接建立前的网络错误） */
const MAX_RETRIES = 2
/** 重连基础延迟（ms），指数退避 */
const RETRY_BASE_DELAY = 1000
/**
 * 空闲超时（ms）：超过此时间未收到任何数据（含心跳 ping）则判定连接中断。
 * 后端每 15s 下发一次 ping，故 60s 足以容忍若干次丢包/抖动。
 */
const STREAM_IDLE_TIMEOUT = 60_000
/**
 * 总超时（ms）：覆盖"生成 + 语义审核"的整轮上限。
 * 后端高风险答案先生成、经语义审核后才下发，最长约 4 分钟（llmStreamTimeout），
 * 故总超时须显著大于该值——空闲超时无法覆盖此阶段（心跳会持续刷新空闲计时）。
 */
const STREAM_TOTAL_TIMEOUT = 5 * 60_000

/** 独立提示（notice 事件） */
interface ChatNotice {
  kind: NoticeKind
  text: string
}

export function useSSEChat(options: UseSSEChatOptions) {
  const isStreaming = ref(false)
  const currentContent = ref('')
  const references = ref<Reference[]>([])
  /** 独立提示（紧急就医 / 超时），不进入答案正文 */
  const notices = ref<ChatNotice[]>([])
  const crisis = ref<{ answer: string } | null>(null)
  const error = ref<string | null>(null)
  const errorCode = ref('')
  /** 本轮权威结果（result 事件）：真实消息 ID / 最终 result_code / 最终引用 */
  const result = ref<TurnResult | null>(null)
  /** 当前处理阶段（stage 事件）— 仅用于展示状态文案；空串表示尚未收到 */
  const stage = ref('')
  /** 用户主动中止标记 — 用于上层区分"完整回答"与"被截断" */
  const aborted = ref(false)
  const controller = shallowRef<AbortController | null>(null)
  /** 后续请求使用的会话 ID */
  const conversationId = ref(options.conversationId)
  /** 重连剩余次数 */
  let retryCount = 0

  async function sendQuestion(question: string) {
    isStreaming.value = true
    currentContent.value = ''
    references.value = []
    notices.value = []
    crisis.value = null
    result.value = null
    stage.value = ''
    error.value = null
    errorCode.value = ''
    aborted.value = false
    retryCount = MAX_RETRIES
    // 幂等标识：一次发送的多次自动重试复用同一值，服务端据此回放而非重复生成。
    const requestId = crypto.randomUUID()
    const authenticated = !!getAccessToken()

    let idleTimer: ReturnType<typeof setTimeout> | null = null
    let totalTimer: ReturnType<typeof setTimeout> | null = null

    const resetIdleTimer = () => {
      if (idleTimer) clearTimeout(idleTimer)
      idleTimer = setTimeout(() => {
        error.value = '连接超时，请重试'
        controller.value?.abort()
      }, STREAM_IDLE_TIMEOUT)
    }

    // 总超时覆盖"生成 + 审核"整轮：心跳只刷新空闲计时，无法覆盖这一阶段。
    const startTotalTimer = () => {
      if (totalTimer) clearTimeout(totalTimer)
      totalTimer = setTimeout(() => {
        error.value = '回答生成超时，请重试'
        controller.value?.abort()
      }, STREAM_TOTAL_TIMEOUT)
    }

    try {
      while (true) {
        controller.value = new AbortController()
        const signal = controller.value.signal
        let receivedAnyEvent = false
        let receivedDone = false
        let answer = ''
        const pending: { turn?: TurnResult } = {}
        let receivedConversation = ''
        const invalid = new Error('未能核验完整回答，请重新提问')

        try {
          const body: ChatStreamRequest = {
            message: question,
            conversation_id: conversationId.value,
            request_id: requestId,
          }
          // 科室仅在开启新会话时携带（具体 id=锁定科室）。问答已取消"全部科室"选项，
          // 前端默认选中后端标记的 is_default（公共科室）；缺省时由后端落到默认责任科室。
          // 已有会话的科室由服务端按会话锁定值决定：继续携带前端的默认值 0 会被后端判为
          // "会话中切换知识库"（CHAT_DEPT_LOCKED 409），导致历史会话无法续聊。
          if (!conversationId.value && options.selectedDeptId != null) {
            body.selected_dept_id = options.selectedDeptId
          }

          if (authenticated !== !!getAccessToken()) {
            error.value = '登录状态已变化，请重新登录或新建咨询'
            return
          }
          const response = await openChatStream(body, signal)

          if (response.status === 401) {
            error.value = '登录已失效，请重新登录或新建咨询'
            return
          }
          if (!response.ok) {
            let msg = `请求失败 (${response.status})`
            try {
              const errBody = await response.json()
              if (typeof errBody?.code === 'string') errorCode.value = errBody.code
              if (typeof errBody?.message === 'string') msg = errBody.message
            } catch { /* 非 JSON 响应，用默认消息 */ }
            error.value = msg
            return
          }

          const reader = response.body?.getReader()
          if (!reader) throw new Error('无法读取响应流')

          resetIdleTimer()
          startTotalTimer()

          receivedAnyEvent = true
          const decoder = new TextDecoder('utf-8', { fatal: true })
          let buffer = ''
          let currentEvent = 'message'
          let dataLines: string[] = []

          const dispatch = () => {
            const eventName = currentEvent
            currentEvent = 'message'
            if (!dataLines.length && eventName === 'message') return
            const raw = dataLines.join('\n')
            dataLines = []
            if (eventName === 'ping') return
            if (receivedDone) throw invalid
            if (eventName === 'done') {
              if (raw !== '[DONE]' || !pending.turn || !receivedConversation || !validResult(pending.turn, answer, !!crisis.value)) throw invalid
              receivedDone = true
              return
            }
            let e: SSEEvent
            try {
              e = { type: eventName, data: JSON.parse(raw) } as SSEEvent
            } catch {
              throw invalid
            }
            if (!e.data || pending.turn) throw invalid
            switch (e.type) {
              case 'conversation': {
                const id = e.data.conversation_id
                if (receivedConversation || typeof id !== 'string' || !id ||
                    (conversationId.value && conversationId.value !== id)) throw invalid
                receivedConversation = id
                // 匿名首轮只有收到完整终态后才有本地快照，断流时不可复用临时 ID。
                if (authenticated) conversationId.value = id
                break
              }
              case 'stage':
                stage.value = e.data.stage
                break
              case 'references':
                if (!Array.isArray(e.data)) throw invalid
                break // 仅以 result 中的最终引用为准
              case 'answer_replaced':
                if (answer || e.data.mode !== 'replace' || typeof e.data.text !== 'string' || !e.data.text.trim()) throw invalid
                answer = e.data.text
                break
              case 'notice':
                if (typeof e.data.text !== 'string' || !e.data.text.trim() || e.data.kind !== 'emergency') throw invalid
                notices.value = [...notices.value, e.data]
                break
              case 'crisis':
                if (crisis.value || typeof e.data.answer !== 'string' || !e.data.answer.trim()) throw invalid
                crisis.value = e.data
                break
              case 'result':
                pending.turn = e.data
                break
              case 'error':
                errorCode.value = e.data.code ?? ''
                throw new Error(typeof e.data.message === 'string' ? e.data.message : invalid.message)
              default:
                throw invalid
            }
          }

          while (true) {
            const { done, value } = await reader.read()
            if (signal.aborted) return
            if (done) break

            resetIdleTimer()
            buffer += decoder.decode(value, { stream: true })
            const lines = buffer.split('\n')
            buffer = lines.pop() ?? ''

            for (const line of lines) {
              if (line === '' || line === '\r') {
                dispatch()
                continue
              }
              const parsed = parseSSELine(line)
              if (parsed?.event !== undefined) {
                currentEvent = parsed.event
              } else if (parsed?.data !== undefined) {
                dataLines.push(parsed.data)
              }
            }
          }
          buffer += decoder.decode()
          if (!pending.turn || !receivedDone || buffer.trim() || dataLines.length || currentEvent !== 'message') {
            error.value = '连接中断，未收到完整回答，请重新提问'
            return
          }
          if (aborted.value || error.value) return
          if (!crisis.value) conversationId.value = receivedConversation
          result.value = pending.turn
          references.value = pending.turn.references
          // 同一急救指引在完整回答可见后只展示一次。断流时保留独立提示。
          notices.value = notices.value.filter(notice => notice.text !== answer)
          currentContent.value = answer
          return
        } catch (err) {
          if ((err as Error).name === 'AbortError') {
            if (!aborted.value && error.value) {
              // 空闲超时：error 已设置，不覆盖
            } else {
              aborted.value = true
            }
            return
          }
          if (retryCount > 0 && !aborted.value && !receivedAnyEvent) {
            retryCount--
            if (idleTimer) clearTimeout(idleTimer)
            const delay = RETRY_BASE_DELAY * (MAX_RETRIES - retryCount)
            await new Promise(r => setTimeout(r, delay))
            if (!aborted.value) {
              continue
            }
          }
          if (!aborted.value) {
            controller.value.abort()
            error.value = (err as Error).message
          }
          return
        }
      }
    } finally {
      if (idleTimer) clearTimeout(idleTimer)
      if (totalTimer) clearTimeout(totalTimer)
      isStreaming.value = false
      controller.value = null
    }
  }

  function abort() {
    aborted.value = true
    controller.value?.abort()
  }

  /** 关闭一条独立提示（仅本地展示层面移除） */
  function dismissNotice(index: number) {
    notices.value = notices.value.filter((_, i) => i !== index)
  }

  onUnmounted(() => {
    if (controller.value) {
      aborted.value = true
      controller.value.abort()
    }
  })

  return {
    isStreaming,
    currentContent,
    references,
    notices,
    crisis,
    error,
    errorCode,
    result,
    stage,
    aborted,
    conversationId,
    sendQuestion,
    abort,
    dismissNotice,
  }
}
