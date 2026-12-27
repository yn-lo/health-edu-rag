<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { ChevronDown, Mic, Send, Square, Stethoscope } from '@lucide/vue'
import { useDsDialog, useDsToast, useFontScale } from '@/shared'

const props = withDefaults(defineProps<{
  departmentName?: string
  loading?: boolean
  disabled?: boolean
  home?: boolean
  placeholder?: string
  limit?: number
}>(), {
  departmentName: '选择科室',
  placeholder: '请输入您的健康问题…',
  limit: 2000,
})
const emit = defineEmits<{ send: [text: string], stop: [], openDeptPicker: [] }>()
const inputText = defineModel<string>({ required: true })
const field = ref<HTMLTextAreaElement>()
const { showFailToast } = useDsToast()
const { showConfirmDialog } = useDsDialog()
const { scale, careMode } = useFontScale()

// 仅在用户主动开启后调用浏览器的语音服务，转写后仍需手动发送。
type Recognizer = {
  lang: string
  start(): void
  stop(): void
  abort(): void
  onresult: (event: SpeechRecognitionEvent) => void
  onend: () => void
  onerror: (event: SpeechRecognitionErrorEvent) => void
}
const web = window as Window & { SpeechRecognition?: new () => Recognizer, webkitSpeechRecognition?: new () => Recognizer }
const Recognition = web.SpeechRecognition ?? web.webkitSpeechRecognition
let recognition: Recognizer | undefined
const listening = ref(false)
const canSend = computed(() => !!inputText.value.trim() && !props.disabled && !listening.value && inputText.value.length <= props.limit)

function cancelVoice() {
  const current = recognition
  recognition = undefined
  current?.abort()
  listening.value = false
}
onUnmounted(cancelVoice)

async function dictate() {
  if (recognition) {
    recognition.stop()
    return
  }
  if (!Recognition) return
  try {
    await showConfirmDialog({
      title: '使用语音输入',
      message: '浏览器可能将语音发送到其识别服务。请避免说出姓名、证件号等信息。识别后请核对文字再发送。',
      confirmButtonText: '开始说话',
    })
  } catch (error) {
    if (error === 'cancel') return
    throw error
  }
  if (!field.value) return
  const session = new Recognition()
  recognition = session
  session.lang = 'zh-CN'
  session.onresult = e => {
    if (recognition !== session) return
    const transcript = e.results[0]![0]!.transcript
    if (inputText.value.length + transcript.length > props.limit) {
      showFailToast('语音内容超出字数限制，请分段输入')
      return
    }
    inputText.value += transcript
  }
  session.onend = () => {
    if (recognition !== session) return
    listening.value = false
    recognition = undefined
  }
  session.onerror = e => {
    if (recognition !== session) return
    showFailToast(e.error === 'not-allowed' ? '请允许麦克风权限或使用文字输入' : '未能识别语音，请重试或使用文字输入')
    session.onend()
  }
  try {
    listening.value = true
    session.start()
  } catch (error) {
    session.onend()
    if (!(error instanceof DOMException)) throw error
    showFailToast('无法启动语音输入，请使用键盘输入')
  }
}

function resize() {
  const el = field.value!
  el.style.height = 'auto'
  el.style.height = el.scrollHeight + 'px'
}
onMounted(resize)
watch([inputText, scale, careMode], resize, { flush: 'post' })

function send() {
  if (canSend.value && !props.loading) emit('send', inputText.value.trim())
}
function enter(e: KeyboardEvent) {
  if (e.shiftKey || e.isComposing) return
  e.preventDefault()
  send()
}
function focus() {
  nextTick(() => field.value?.focus())
}
defineExpose({ focus })
</script>

<template>
  <div class="care-composer" :class="{ 'care-start': home || careMode }">
    <textarea ref="field" v-model="inputText" :rows="1" :placeholder="placeholder"
      aria-label="输入健康问题" :maxlength="limit" :disabled="disabled" @keydown.enter="enter" />
    <button class="care-dept" aria-label="选择科室" :title="departmentName" :disabled="loading || listening" @click="emit('openDeptPicker')">
      <Stethoscope :size="18" /><span>{{ departmentName }}</span><ChevronDown :size="14" />
    </button>
    <button v-if="Recognition && !loading && (!inputText.trim() || home || careMode || listening)"
      class="care-icon care-mic" :aria-label="listening ? '结束录音' : '语音输入'"
      :disabled="disabled" :aria-pressed="listening" @click="dictate">
      <Square v-if="listening" :size="18" fill="currentColor" /><Mic v-else :size="22" />
      <span v-if="careMode">{{ listening ? '结束' : '语音' }}</span>
    </button>
    <button v-if="loading || inputText.trim() || careMode" class="care-send" :aria-label="loading ? '停止生成' : '发送'"
      :disabled="!loading && !canSend" @click="loading ? emit('stop') : send()">
      <Square v-if="loading" :size="16" fill="currentColor" /><Send v-else :size="20" :stroke-width="2" aria-hidden="true" />
      <span v-if="careMode">{{ loading ? '停止' : '发送' }}</span>
    </button>
    <p v-if="listening" role="status" class="care-muted">正在听，请说话…</p>
    <p v-if="inputText.length > limit" role="alert">请将问题缩短至 {{ limit }} 字以内</p>
  </div>
</template>
