/**
 * useSSEChat composable 单元测试
 * 覆盖：POST + JSON body、conversation 事件、完整结果校验、
 *       SSE 流式解析（标准 event:/data: 帧）、HTTP 错误、AbortError、Authorization 头注入
 */
import { describe, it, expect, beforeEach, afterEach, onTestFinished, vi } from 'vitest'
import { createApp } from 'vue'
import { useSSEChat } from '@/chat/composables/useSSEChat'
import { mockFetchRouter, jsonRes } from './helpers/mock-fetch'

// 在真实组件生命周期内注册和执行流清理钩子。
function mountChat(options: Parameters<typeof useSSEChat>[0], createChat = useSSEChat) {
  let chat!: ReturnType<typeof useSSEChat>
  const app = createApp({
    setup() {
      chat = createChat(options)
      return () => null
    },
  })
  app.mount(document.createElement('div'))
  onTestFinished(() => app.unmount())
  return chat
}

/** 构造 SSE 格式的 ReadableStream */
function makeSSEStream(chunks: string[]): ReadableStream<Uint8Array> {
  const encoder = new TextEncoder()
  return new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk))
      }
      controller.close()
    },
  })
}

/** 构造成功 Response */
function makeOkResponse(stream: ReadableStream<Uint8Array>): Response {
  return new Response(stream, { status: 200, headers: { 'content-type': 'text/event-stream' } })
}

/** 构造错误 Response（后端 {code,message} 格式） */
function makeErrorResponse(status: number, message?: string): Response {
  const body = message ? JSON.stringify({ message }) : ''
  return new Response(body, { status, headers: { 'content-type': 'application/json' } })
}

describe('useSSEChat', () => {
  const originalFetch = globalThis.fetch

  beforeEach(() => {
    localStorage.clear()
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
    vi.restoreAllMocks()
  })

  // ── POST + JSON body ──────────────────────────────────────────

  it('使用 POST 方法 + JSON body 发送（非 GET query）', async () => {
    const fetchSpy = vi.fn().mockResolvedValue(makeOkResponse(makeSSEStream([])))
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { sendQuestion } = mountChat({ conversationId: '' })
    await sendQuestion('头痛怎么办')

    expect(fetchSpy).toHaveBeenCalledTimes(1)
    const [url, init] = fetchSpy.mock.calls[0] as [string, RequestInit]
    // URL 不含 query 参数（PHI 不泄露到日志）
    expect(url).not.toContain('?')
    expect(init.method).toBe('POST')
    const body = JSON.parse(init.body as string)
    expect(body.message).toBe('头痛怎么办')
    expect(body.conversation_id).toBe('')
  })

  it('新会话携带 selectedDeptId（科室随会话锁定）', async () => {
    const fetchSpy = vi.fn().mockResolvedValue(makeOkResponse(makeSSEStream([])))
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { sendQuestion } = mountChat({ conversationId: '', selectedDeptId: 3 })
    await sendQuestion('头痛怎么办')

    const [, init] = fetchSpy.mock.calls[0] as [string, RequestInit]
    const body = JSON.parse(init.body as string)
    expect(body.selected_dept_id).toBe(3)
  })

  it('已有会话不携带 selectedDeptId（由服务端采用会话锁定科室，否则会被判 CHAT_DEPT_LOCKED）', async () => {
    const fetchSpy = vi.fn().mockResolvedValue(makeOkResponse(makeSSEStream([])))
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { sendQuestion } = mountChat({ conversationId: 'conv-1', selectedDeptId: 0 })
    await sendQuestion('继续')

    const [, init] = fetchSpy.mock.calls[0] as [string, RequestInit]
    const body = JSON.parse(init.body as string)
    expect(body.conversation_id).toBe('conv-1')
    expect(body.selected_dept_id).toBeUndefined()
  })

  it('无 selectedDeptId 时 body 不含该字段', async () => {
    const fetchSpy = vi.fn().mockResolvedValue(makeOkResponse(makeSSEStream([])))
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { sendQuestion } = mountChat({ conversationId: 'conv-1' })
    await sendQuestion('hi')

    const [, init] = fetchSpy.mock.calls[0] as [string, RequestInit]
    const body = JSON.parse(init.body as string)
    expect(body.selected_dept_id).toBeUndefined()
  })

  // ── conversation 事件 ─────────────────────────────────────────

  it('匿名首轮流无效时不绑定未完成的会话', async () => {
    const fetchSpy = vi.fn().mockResolvedValue(
      makeOkResponse(makeSSEStream([
        'event: conversation\ndata: {"conversation_id":"new-conv-id"}\n\n',
        'event: token\ndata: ok\n\n',
      ])),
    )
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { conversationId, sendQuestion } = mountChat({ conversationId: '' })
    expect(conversationId.value).toBe('')
    await sendQuestion('hi')

    expect(conversationId.value).toBe('')
  })

  it('后续请求使用 conversation 事件更新后的 ID', async () => {
    let callCount = 0
    const fetchSpy = vi.fn().mockImplementation(() => {
      callCount++
      if (callCount === 1) {
        return Promise.resolve(makeOkResponse(makeSSEStream([
          'event: conversation\ndata: {"conversation_id":"server-id"}\n\n',
          answer, result, done,
        ])))
      }
      return Promise.resolve(makeOkResponse(makeSSEStream([
        'event: done\ndata: [DONE]\n\n',
      ])))
    })
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { sendQuestion } = mountChat({ conversationId: '' })
    await sendQuestion('第一条')
    await sendQuestion('第二条')

    const [, init2] = fetchSpy.mock.calls[1] as [string, RequestInit]
    const body2 = JSON.parse(init2.body as string)
    expect(body2.conversation_id).toBe('server-id')
  })

  // ── stage 阶段进度 ────────────────────────────────────────────

  const frame = (name: string, data: unknown) => 'event: ' + name + '\ndata: ' + JSON.stringify(data) + '\n\n'
  const conversation = frame('conversation', { conversation_id: 'conv-1' })
  const answer = frame('answer_replaced', { mode: 'replace', text: '周一开放。[资料1]' })
  const reference = { article_id: '22', article_version: 3, article_title: '窗口', content: '周一开放' }
  const turn = { turn_id: 't', user_message_id: 'u', assistant_message_id: 'a', result_code: 'ANSWERED', references: [reference] }
  const result = frame('result', turn)
  const done = 'event: done\ndata: [DONE]\n\n'
  const ping = 'event: ping\ndata: now\n\n'

  it('心跳和进度独立，只有完整终态可展示并携带版本', async () => {
    const sse = mountChat({ conversationId: '' })
    let stream!: ReadableStreamDefaultController<Uint8Array>
    globalThis.fetch = vi.fn().mockResolvedValue(makeOkResponse(new ReadableStream({ start(c) { stream = c } })))
    const sending = sse.sendQuestion('模拟问题')
    const encoder = new TextEncoder()
    stream.enqueue(encoder.encode(conversation + frame('stage', { stage: 'reviewing' }) + ping + answer + result))
    await vi.waitFor(() => expect(sse.stage.value).toBe('reviewing'))
    expect(sse.currentContent.value).toBe('')
    expect(sse.references.value).toEqual([])
    expect(sse.result.value).toBeNull()
    stream.enqueue(encoder.encode(done))
    stream.close()
    await sending
    expect(sse.currentContent.value).toBe('周一开放。[资料1]')
    expect(sse.result.value).toEqual(turn)
    expect(sse.references.value).toEqual([reference])
    expect(sse.error.value).toBeNull()
  })

  it.each([
    ping, answer, answer + result, answer + done, answer + result + 'event: done\ndata: x\n\n',
    answer + result + done.trim(), answer + 'event: result\ndata: {bad}\n\n' + done,
    'event: token\ndata: 草稿\n\n' + answer + result + done,
    answer + answer + result + done, answer + result + result + done,
    frame('answer_replaced', { mode: 'append', text: '片段' }) + result + done,
    answer + frame('result', { ...turn, references: [] }) + done,
    answer + frame('result', { ...turn, references: [{ ...reference, article_version: 0 }] }) + done,
    answer + frame('result', { ...turn, references: [{ ...reference, article_title: '  ' }] }) + done,
    frame('answer_replaced', { mode: 'replace', text: '周一开放。[资料1][资料2]' }) +
      frame('result', { ...turn, references: [reference, { ...reference, article_version: 3 }] }) + done,
    answer + frame('result', { ...turn, result_code: 'PARTIAL' }) + done,
    frame('answer_replaced', { mode: 'replace', text: '周一开放。[资料2]' }) + result + done,
  ])('断流或无效结果不发布正文 #%#', async (data) => {
    globalThis.fetch = vi.fn().mockResolvedValue(makeOkResponse(makeSSEStream([conversation, data])))
    const sse = mountChat({ conversationId: '' })
    await sse.sendQuestion('模拟问题')
    expect(sse.currentContent.value).toBe('')
    expect(sse.references.value).toEqual([])
    expect(sse.result.value).toBeNull()
    expect(sse.error.value).toBeTruthy()
    expect(globalThis.fetch).toHaveBeenCalledTimes(1)
  })

  it('首轮收到会话 ID 后主动停止，不绑定该会话或展示草稿', async () => {
    const sse = mountChat({ conversationId: '' })
    let stream!: ReadableStreamDefaultController<Uint8Array>
    globalThis.fetch = vi.fn().mockResolvedValue(makeOkResponse(new ReadableStream({ start(c) { stream = c } })))
    const sending = sse.sendQuestion('模拟问题')
    stream.enqueue(new TextEncoder().encode(conversation + frame('stage', { stage: 'composing' }) + answer))
    await vi.waitFor(() => expect(sse.stage.value).toBe('composing'))
    sse.abort()
    stream.close()
    await sending
    expect(sse.conversationId.value).toBe('')
    expect(sse.currentContent.value).toBe('')
    expect(sse.aborted.value).toBe(true)
  })

  it('独立急症提示在断流后仍可见，可手动关闭', async () => {
    const notice = { kind: 'emergency', text: '模拟提示' }
    globalThis.fetch = vi.fn().mockResolvedValue(makeOkResponse(makeSSEStream([conversation, frame('notice', notice)])))
    const sse = mountChat({ conversationId: '' })
    await sse.sendQuestion('模拟问题')
    expect(sse.notices.value).toEqual([notice])
    sse.dismissNotice(0)
    expect(sse.notices.value).toEqual([])
  })

  it('同一发送的自动重试复用同一 request_id（服务端据此幂等回放）', async () => {
    let callCount = 0
    const fetchSpy = vi.fn().mockImplementation(() => {
      callCount++
      if (callCount === 1) return Promise.reject(new Error('network down'))
      return Promise.resolve(makeOkResponse(makeSSEStream([])))
    })
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { sendQuestion } = mountChat({ conversationId: 'conv-1' })
    await sendQuestion('hi')

    expect(fetchSpy).toHaveBeenCalledTimes(2)
    const body1 = JSON.parse((fetchSpy.mock.calls[0] as [string, RequestInit])[1].body as string)
    const body2 = JSON.parse((fetchSpy.mock.calls[1] as [string, RequestInit])[1].body as string)
    expect(body1.request_id).toBeTruthy()
    expect(body2.request_id).toBe(body1.request_id)
  })

  // ── 原有事件解析 ──────────────────────────────────────────────

  it('解析 crisis 事件（answer）', async () => {
    const crisisData = { answer: '请拨打热线 400-161-9995' }
    const fetchSpy = vi.fn().mockResolvedValue(
      makeOkResponse(makeSSEStream([
        `event: crisis\ndata: ${JSON.stringify(crisisData)}\n\n`,
      ])),
    )
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { crisis, sendQuestion } = mountChat({ conversationId: 'conv-1' })
    await sendQuestion('hi')

    expect(crisis.value).toEqual(crisisData)
  })

  it('解析 error 事件（{message} JSON）', async () => {
    const fetchSpy = vi.fn().mockResolvedValue(
      makeOkResponse(makeSSEStream([
        'event: error\ndata: {"message":"流式错误"}\n\n',
      ])),
    )
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { error, sendQuestion } = mountChat({ conversationId: 'conv-1' })
    await sendQuestion('hi')

    expect(error.value).toBe('流式错误')
  })

  // ── 鉴权头 ────────────────────────────────────────────────────

  it('Authorization 头从 localStorage 注入', async () => {
    localStorage.setItem('hn_access_token', 'test-token')
    const fetchSpy = vi.fn().mockResolvedValue(makeOkResponse(makeSSEStream([])))
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { sendQuestion } = mountChat({ conversationId: 'conv-1' })
    await sendQuestion('hi')

    const init = fetchSpy.mock.calls[0]?.[1] as RequestInit | undefined
    const headers = init?.headers as Record<string, string> | undefined
    expect(headers?.Authorization).toBe('Bearer test-token')
  })

  it('无 token 时不带 Authorization 头', async () => {
    const fetchSpy = vi.fn().mockResolvedValue(makeOkResponse(makeSSEStream([])))
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { sendQuestion } = mountChat({ conversationId: 'conv-1' })
    await sendQuestion('hi')

    const init = fetchSpy.mock.calls[0]?.[1] as RequestInit | undefined
    const headers = init?.headers as Record<string, string> | undefined
    expect(headers?.Authorization).toBeUndefined()
  })

  // ── 错误处理 ──────────────────────────────────────────────────

  it('HTTP 错误时设置 error 并解析 message', async () => {
    const fetchSpy = vi.fn().mockResolvedValue(makeErrorResponse(500, '内部错误'))
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { error, isStreaming, sendQuestion } = mountChat({ conversationId: 'conv-1' })
    await sendQuestion('hi')

    expect(error.value).toBe('内部错误')
    expect(isStreaming.value).toBe(false)
  })

  it('HTTP 错误且响应非 JSON 时使用默认错误消息', async () => {
    const fetchSpy = vi.fn().mockResolvedValue(new Response('plain text', { status: 502 }))
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { error, sendQuestion } = mountChat({ conversationId: 'conv-1' })
    await sendQuestion('hi')

    expect(error.value).toContain('502')
  })

  it('AbortError 静默 error，但标记 aborted=true', async () => {
    const abortErr = new DOMException('aborted', 'AbortError')
    const fetchSpy = vi.fn().mockRejectedValue(abortErr)
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { error, aborted, isStreaming, sendQuestion } = mountChat({ conversationId: 'conv-1' })
    await sendQuestion('hi')

    expect(error.value).toBeNull()
    expect(aborted.value).toBe(true)
    expect(isStreaming.value).toBe(false)
  })

  it('非 AbortError 的网络异常写入 error', async () => {
    const fetchSpy = vi.fn().mockRejectedValue(new Error('network down'))
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { error, sendQuestion } = mountChat({ conversationId: 'conv-1' })
    await sendQuestion('hi')

    expect(error.value).toBe('network down')
  })

  it('abort() 触发 AbortController.abort 并标记 aborted', async () => {
    const fetchSpy = vi.fn().mockImplementation((_url: string, init: RequestInit) => {
      return new Promise<Response>((_, reject) => {
        init.signal?.addEventListener('abort', () => {
          reject(new DOMException('aborted', 'AbortError'))
        })
      })
    })
    globalThis.fetch = fetchSpy as unknown as typeof globalThis.fetch

    const { aborted, sendQuestion, abort } = mountChat({ conversationId: 'conv-1' })
    const promise = sendQuestion('hi')
    abort()
    await promise

    expect(aborted.value).toBe(true)
  })

  // ── 会话失效降级 ──────────────────────────────────────────────

  it('401 + refresh 失败 → 停止续聊，禁止匿名转发', async () => {
    localStorage.setItem('hn_access_token', 'expired-access')
    localStorage.setItem('hn_refresh_token', 'invalid-refresh')
    // ofetch 在模块加载时捕获 globalThis.fetch，需在 mock 之后重新加载被测模块
    vi.resetModules()
    const router = mockFetchRouter()
    router.addMatcher({
      name: 'refresh',
      match: (url) => url.includes('/api/auth/refresh'),
      respond: () => jsonRes(401, { message: 'refresh token 已失效' }),
    })
    router.addMatcher({
      name: 'auth-stream',
      match: (url) => url.includes('/api/chat/stream'),
      respond: () => jsonRes(401, { message: '无效的访问令牌' }),
    })
    router.addMatcher({
      name: 'anon-stream',
      match: (url) => url.includes('/api/public/chat/stream'),
      respond: () => makeOkResponse(makeSSEStream(['event: done\ndata: [DONE]\n\n'])),
    })

    const { useSSEChat: freshUseSSEChat } = await import('@/chat/composables/useSSEChat')
    const { sendQuestion, error } = mountChat({ conversationId: 'conv-1' }, freshUseSSEChat)
    await sendQuestion('hi')

    expect(router.callsFor((u) => u.includes('/api/chat/stream'))).toBe(1)
    expect(router.callsFor((u) => u.includes('/api/public/chat/stream'))).toBe(0)
    expect(error.value).toContain('重新登录')
    expect(localStorage.getItem('hn_access_token')).toBeNull()
    expect(localStorage.getItem('hn_refresh_token')).toBeNull()
  })
})
