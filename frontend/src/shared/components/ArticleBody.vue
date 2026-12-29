<script setup lang="ts">
import { computed } from 'vue'
import MarkdownIt from 'markdown-it'
import { sanitizeHtml } from '@/shared/utils/sanitize-html'

const props = defineProps<{ content: string }>()
const md = new MarkdownIt({ html: true, breaks: true, linkify: true })
const rendered = computed(() => sanitizeHtml(md.render(props.content)))
</script>

<template>
  <div class="markdown-body" v-html="rendered" />
</template>
