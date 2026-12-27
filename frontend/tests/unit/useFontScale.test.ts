/**
 * 患者端字号档位 composable 测试
 * 覆盖：默认档位、切换持久化、根节点类名切换、入口初始化读取存储
 */
import { describe, it, expect, beforeEach } from 'vitest'
import { useFontScale, initFontScale } from '@/shared/composables/useFontScale'

const FONT_SCALE_KEY = 'hn_font_scale'
const LARGE_CLASS = 'font-scale-large'

describe('useFontScale', () => {
  beforeEach(() => {
    localStorage.clear()
    document.documentElement.classList.remove(LARGE_CLASS)
    initFontScale()
  })

  it('默认档位为 standard，根节点无大字号类', () => {
    const { scale } = useFontScale()
    expect(scale.value).toBe('standard')
    expect(document.documentElement.classList.contains(LARGE_CLASS)).toBe(false)
  })

  it('切换为大字号同步 DOM 与 localStorage', () => {
    const { scale, setFontScale } = useFontScale()
    setFontScale('large')
    expect(scale.value).toBe('large')
    expect(localStorage.getItem(FONT_SCALE_KEY)).toBe('large')
    expect(document.documentElement.classList.contains(LARGE_CLASS)).toBe(true)
  })

  it('刷新后恢复特大字，切换档位只保留一种字号类', () => {
    const { scale, setFontScale } = useFontScale()
    setFontScale('extra-large')
    expect(localStorage.getItem(FONT_SCALE_KEY)).toBe('extra-large')
    const classes = document.documentElement.classList
    classes.remove('font-scale-extra-large')
    initFontScale()
    expect(scale.value).toBe('extra-large')
    expect(classes.contains('font-scale-extra-large')).toBe(true)
    setFontScale('large')
    expect(classes.contains('font-scale-extra-large')).toBe(false)
    expect(classes.contains(LARGE_CLASS)).toBe(true)
  })

  it('关怀模式首次使用大字，两个模式分别记住用户选择', () => {
    const { scale, setFontScale, careMode, setCareMode } = useFontScale()
    setFontScale('extra-large')
    setCareMode(true)
    expect(scale.value).toBe('large')
    setFontScale('standard')
    initFontScale()
    expect(careMode.value).toBe(true)
    expect(scale.value).toBe('standard')
    setCareMode(false)
    expect(document.documentElement.classList.contains('care-mode')).toBe(false)
    expect(scale.value).toBe('extra-large')
  })

  it('切回标准档移除根节点类并更新存储', () => {
    const { scale, setFontScale } = useFontScale()
    setFontScale('large')
    setFontScale('standard')
    expect(scale.value).toBe('standard')
    expect(localStorage.getItem(FONT_SCALE_KEY)).toBe('standard')
    expect(document.documentElement.classList.contains(LARGE_CLASS)).toBe(false)
  })

  it('入口初始化读取已保存的大字号档位', () => {
    localStorage.setItem(FONT_SCALE_KEY, 'large')
    initFontScale()
    const { scale } = useFontScale()
    expect(scale.value).toBe('large')
    expect(document.documentElement.classList.contains(LARGE_CLASS)).toBe(true)
  })
})
