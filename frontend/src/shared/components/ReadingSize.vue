<script setup lang="ts">
import { ref } from 'vue'
import { X } from '@lucide/vue'
import DsPopup from './DsPopup.vue'
import { useFontScale } from '../composables/useFontScale'

const open = ref(false)
const { scale, setFontScale, options, careMode, setCareMode } = useFontScale()
</script>

<template>
  <button type="button" class="care-size" aria-label="调整字号" aria-haspopup="dialog" @click="open = true">
    <slot><span aria-hidden="true">{{ careMode ? '字号' : 'Aa' }}</span></slot>
  </button>
  <DsPopup v-if="open" v-model:show="open">
    <section role="dialog" aria-label="阅读设置" class="care-sheet" @keydown.esc="open = false">
      <div class="care-between">
        <h2>阅读设置</h2>
        <button class="care-icon" aria-label="关闭阅读设置" @click="open = false"><X :size="22" /></button>
      </div>
      <p class="care-size-preview">这是您阅读回答和健康文章时的文字大小。</p>
      <div class="care-scale" role="group" aria-label="字号选择">
        <button v-for="item in options" :key="item.value" :aria-pressed="scale === item.value" @click="setFontScale(item.value)">
          {{ item.label }}
        </button>
      </div>
      <label class="care-between care-switch">
        <span>关怀模式<small class="block care-muted">放大操作按钮，增加文字提示。两种模式分别记住字号。</small></span>
        <span class="ds-switch">
          <input class="ds-switch__input" type="checkbox" role="switch" aria-label="关怀模式" :checked="careMode"
            @change="setCareMode(($event.target as HTMLInputElement).checked)">
          <span class="ds-switch__track"><span class="ds-switch__thumb" /></span>
        </span>
      </label>
      <button class="ds-btn ds-btn--primary ds-btn--block" @click="open = false">完成</button>
    </section>
  </DsPopup>
</template>
