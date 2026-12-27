import { ref } from 'vue'

const FONT_SCALE_KEY = 'hn_font_scale'
const CARE_MODE_KEY = 'hn_care_mode'
const CARE_SCALE_KEY = 'hn_care_font_scale'
const options = [
  { value: 'standard', label: '标准' },
  { value: 'large', label: '大字' },
  { value: 'extra-large', label: '特大字' },
] as const

type FontScale = typeof options[number]['value']
const scale = ref<FontScale>('standard')
const careMode = ref(false)

function applyFontScale(value: FontScale) {
  scale.value = value
  document.documentElement.classList.toggle('font-scale-large', value === 'large')
  document.documentElement.classList.toggle('font-scale-extra-large', value === 'extra-large')
}

export function initFontScale() {
  // 分别记住两种模式的字号，退出关怀模式时恢复原来的阅读习惯。
  careMode.value = localStorage.getItem(CARE_MODE_KEY) === '1'
  document.documentElement.classList.toggle('care-mode', careMode.value)
  const saved = localStorage.getItem(careMode.value ? CARE_SCALE_KEY : FONT_SCALE_KEY)
  applyFontScale(options.find(option => option.value === saved)?.value ?? (careMode.value ? 'large' : 'standard'))
}

export function useFontScale() {
  function setFontScale(value: FontScale) {
    localStorage.setItem(careMode.value ? CARE_SCALE_KEY : FONT_SCALE_KEY, value)
    applyFontScale(value)
  }
  function setCareMode(enabled: boolean) {
    localStorage.setItem(CARE_MODE_KEY, enabled ? '1' : '0')
    initFontScale()
  }
  return { scale, setFontScale, options, careMode, setCareMode }
}
