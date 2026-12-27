<script lang="ts">
import { shallowRef } from 'vue'

// 同页的多条回复共用浏览器朗读队列，取消后迟到的回调不能继续播旧内容。
const activeReader = shallowRef<symbol>()
</script>

<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Volume2, Square } from '@lucide/vue'
import { useFontScale, useDsToast } from '@/shared/composables'

const props = defineProps<{ text: () => string }>()
const { showFailToast } = useDsToast()
const { careMode } = useFontScale()
const synth = window.speechSynthesis
const speed = ref(1)
const reader = Symbol()
const current = computed(() => activeReader.value === reader)
let utterance: SpeechSynthesisUtterance | undefined
const label = computed(() => current.value ? '停止朗读' : '朗读')
function stop() {
  if (!current.value) return
  activeReader.value = undefined
  utterance = undefined
  synth.cancel()
}

const MAX_CHUNK_LENGTH = 120
let chunks: string[] = []
function speakNext() {
  const text = chunks.shift()
  if (!text) {
    activeReader.value = undefined
    utterance = undefined
    return
  }
  const part = new SpeechSynthesisUtterance(text)
  part.lang = 'zh-CN'
  part.rate = speed.value
  part.onend = () => {
    if (current.value && utterance === part) speakNext()
  }
  part.onerror = e => {
    if (!current.value || utterance !== part) return
    activeReader.value = undefined
    utterance = undefined
    if (e.error !== 'interrupted' && e.error !== 'canceled') showFailToast('朗读失败，请检查设备语音设置')
  }
  utterance = part
  synth.speak(part)
}

function play() {
  if (current.value) return stop()
  activeReader.value = reader
  synth.cancel()
  const sentence = new RegExp(`[^。！？\\n]{1,${MAX_CHUNK_LENGTH}}[。！？]?`, 'gu')
  chunks = props.text().trim().match(sentence) ?? []
  speakNext()
}

// 浏览器不支持修改正在播放的语速，从当前句重读。
watch(speed, () => {
  if (!current.value || !utterance) return
  chunks.unshift(utterance.text)
  utterance = undefined
  synth.cancel()
  speakNext()
})
onUnmounted(stop)
</script>

<template>
  <div v-if="synth" class="care-audio">
    <button :aria-label="label" :aria-pressed="current" @click="play">
      <Square v-if="current" :size="15" fill="currentColor" /><Volume2 v-else :size="19" />
      <span v-if="careMode">{{ current ? '停止' : '朗读' }}</span>
    </button>
    <select v-if="current || careMode" v-model.number="speed" aria-label="朗读语速">
      <option :value="0.75">慢速</option><option :value="1">正常</option><option :value="1.25">快速</option>
    </select>
  </div>
</template>
