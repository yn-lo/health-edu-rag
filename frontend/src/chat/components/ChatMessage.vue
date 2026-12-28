<script setup lang="ts">
import { computed, ref } from 'vue'
import { Copy, MessageSquareText } from '@lucide/vue'
import MessageContent from './MessageContent.vue'
import ReadAloud from './ReadAloud.vue'
import ReferenceList from './ReferenceList.vue'
import { useCiteScroll } from '@/chat/composables/useCiteScroll'
import { FEEDBACK_OPTIONS, feedbackLabel, type MessageFeedback } from '@/shared/constants/feedback'
import { citedRefs } from '@/shared/utils/citations'
import type { Message, Reference } from '@/shared/types/chat'

const props = withDefaults(defineProps<{
  active: boolean
  topicMatch?: boolean
  message: Message
  feedback?: string
  canFeedback: boolean
  grouped: boolean
}>(), { topicMatch: undefined })

const emit = defineEmits<{
  feedback: [value: MessageFeedback]
  copy: [content: string]
  openArticle: [source: Reference]
}>()

// 演示资料的适用范围也须随朗读和复制保留。
const answer = computed(() => {
  const { content, references } = props.message
  const demo = citedRefs(content, references).some(ref => /虚构|仅供演示|仅用于.{0,8}演示/.test(ref.content))
  return demo ? '此回答引用了演示资料，仅作示例。实际流程请以医院说明为准。\n\n' + content : content
})
const showFeedback = ref(false)
const root = ref<HTMLElement | null>(null)
function speechText() {
  const body = root.value!.querySelector<HTMLElement>('.markdown-content')!.cloneNode(true) as HTMLElement
  body.querySelectorAll('.cite-chip').forEach(chip => chip.remove())
  body.querySelectorAll('p, li, br, h1, h2, h3, h4').forEach(node => node.after('\n'))
  return body.textContent!
}
const { scrollToCite } = useCiteScroll(root)
</script>

<template>
  <div
    v-if="message.role === 'user'"
    ref="root"
    class="chat-row chat-row--user"
    :class="{ 'chat-row--grouped': grouped }"
  >
    <div class="chat-row__content chat-row__content--user">
      <div class="ds-bubble ds-bubble--user">
        <MessageContent :content="message.content" />
      </div>
    </div>
  </div>

  <div
    v-else-if="message.role === 'assistant'"
    ref="root"
    class="chat-row chat-row--ai"
    :class="{ 'chat-row--grouped': grouped }"
  >
    <div class="flex-1 min-w-0 chat-row__content">
      <span v-if="message.result_code === 'PARTIAL'" class="chat-incomplete">回答不完整</span>
      <div class="ds-bubble ds-bubble--ai">
        <MessageContent
          :content="answer"
          :references="message.references"
          @cite="scrollToCite"
        />
      </div>

      <p v-if="topicMatch !== undefined" class="care-verification">
        {{ topicMatch ? '已引用本文，版本一致' : '本次回答未引用所选版本，请以实际来源为准。' }}
      </p>
      <ReferenceList
        :content="message.content"
        :references="message.references"
        @open="emit('openArticle', $event)"
      />

      <div class="feedback-bar">
        <button class="feedback-btn" aria-label="复制内容" @click="emit('copy', answer)">
          <Copy :size="17" /><span class="care-label">复制</span>
        </button>
        <ReadAloud v-if="active" :text="speechText" />
        <button v-if="canFeedback" class="feedback-btn" aria-label="评价回答" :aria-expanded="showFeedback"
          @click="showFeedback = !showFeedback">
          <MessageSquareText :size="18" /><span class="care-label">评价</span>
        </button>
      </div>
      <div v-if="canFeedback && showFeedback" class="care-feedback">
        <span v-if="feedback">已评价为「{{ feedbackLabel(feedback) }}」</span>
        <template v-else>
          <span>回答解决了你的问题吗？</span>
          <div class="care-scale">
            <button v-for="opt in FEEDBACK_OPTIONS" :key="opt.value" type="button"
              @click="emit('feedback', opt.value)">{{ opt.label }}</button>
          </div>
        </template>
      </div>
    </div>
  </div>
</template>
