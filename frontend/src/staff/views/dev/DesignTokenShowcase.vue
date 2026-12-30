<script setup lang="ts">
/* ── 设计令牌展示数据 ── */
/** 品牌/中性色阶（合并两个结构相同的 grid 块，消除模板重复） */
const colorScales = [
 { var: 'brand', label: '品牌色阶 brand-50~950' },
 { var: 'grey', label: '中性灰阶 grey-50~950' },
]
const colorShades = [50, 100, 200, 300, 400, 500, 600, 700, 800, 900, 950]
</script>

<template>
 <!-- ══════════════════════════════════════════════════════
 一、设计令牌 Design Tokens
 ══════════════════════════════════════════════════════ -->

 <!-- ── 1.1 颜色令牌 ── -->
 <section :id="'tokens-colors'" class="px-[var(--spacer-16)] py-[var(--spacer-16)]">
 <h2 class="mb-[var(--spacer-12)] text-heading-sm font-semibold text-text">颜色令牌</h2>

 <!-- 品牌色阶 + 中性灰阶 -->
 <div v-for="scale in colorScales" :key="scale.var">
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">{{ scale.label }}</p>
 <div class="mb-[var(--spacer-16)] grid grid-cols-5 gap-[var(--spacer-8)]">
 <div v-for="shade in colorShades" :key="shade" class="flex flex-col items-center gap-[var(--spacer-4)]">
 <div class="h-10 w-full rounded-[var(--radius-md)]" :style="{ backgroundColor: `var(--${scale.var}-${shade})` }" />
 <span class="text-body-xs text-text-tertiary">{{ shade }}</span>
 </div>
 </div>
 </div>

 <!-- 背景层级 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">背景层级</p>
 <div class="mb-[var(--spacer-16)] flex flex-wrap gap-[var(--spacer-8)]">
 <div v-for="bg in ['base','surface','surface-variant','overlay','overlay-2','overlay-3','overlay-4','menu','tooltip','invert']" :key="bg" class="flex flex-col items-center gap-[var(--spacer-4)]">
 <div class="h-10 w-16 rounded-[var(--radius-md)] border border-[var(--border-neutral-l1)]" :style="{ backgroundColor: `var(--color-${bg})` }" />
 <span class="text-body-xs text-text-tertiary text-center">{{ bg }}</span>
 </div>
 </div>

 <!-- 文本色 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">文本色</p>
 <div class="mb-[var(--spacer-16)] flex flex-wrap gap-[var(--spacer-8)]">
 <div v-for="t in ['text','text-secondary','text-tertiary','text-disabled','text-brand']" :key="t" class="flex items-center gap-[var(--spacer-4)]">
 <div class="h-6 w-6 rounded-[var(--radius-sm)]" :style="{ backgroundColor: `var(--color-${t})` }" />
 <span class="text-body-xs text-text-tertiary">{{ t }}</span>
 </div>
 </div>

 <!-- 状态色 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">状态色</p>
 <div class="mb-[var(--spacer-16)] grid grid-cols-2 gap-[var(--spacer-8)]">
 <div v-for="s in ['success','warning','error','info']" :key="s" class="flex items-center gap-[var(--spacer-8)]">
 <div class="h-8 w-8 rounded-[var(--radius-md)]" :style="{ backgroundColor: `var(--color-${s})` }" />
 <div>
 <p class="text-body-sm text-text-secondary">{{ s }}</p>
 <div class="mt-1 flex gap-1">
 <div class="h-4 w-4 rounded-[var(--radius-xs)]" :style="{ backgroundColor: `var(--color-${s}-hover)` }" />
 <div class="h-4 w-4 rounded-[var(--radius-xs)]" :style="{ backgroundColor: `var(--color-${s}-surface)` }" />
 </div>
 </div>
 </div>
 </div>

 <!-- 辅助色（图表/标签） -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">辅助色 accent（图表/标签）</p>
 <div class="mb-[var(--spacer-16)] flex flex-wrap gap-[var(--spacer-8)]">
 <div v-for="a in ['teal','coral','amber','lime','cyan','blue','magenta','violet','slate']" :key="a" class="flex flex-col items-center gap-[var(--spacer-4)]">
 <div class="h-10 w-10 rounded-[var(--radius-md)]" :style="{ backgroundColor: `var(--accent-${a})` }" />
 <span class="text-body-xs text-text-tertiary">{{ a }}</span>
 </div>
 </div>

 </section>

 <!-- ── 1.2 字体令牌 ── -->
 <section :id="'tokens-typography'" class="px-[var(--spacer-16)] py-[var(--spacer-16)] bg-[var(--bg-base-default)]">
 <h2 class="mb-[var(--spacer-12)] text-heading-sm font-semibold text-text">字体令牌</h2>

 <!-- 字体族 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">字体族</p>
 <div class="mb-[var(--spacer-16)] flex flex-col gap-[var(--spacer-8)] rounded-[var(--radius-card-large)] bg-[var(--bg-white)] p-[var(--spacer-16)] border border-[var(--border-neutral-l1)]">
 <p class="text-body-base" style="font-family: var(--font-family-default)">font-family-default — 系统字体栈（苹方 / HarmonyOS Sans）</p>
 <p class="text-body-base" style="font-family: var(--font-family-heading)">font-family-heading — 同 default</p>
 <p class="text-body-base" style="font-family: var(--font-family-metric)">font-family-metric — 同 default <span class="tabular-nums">0123456789</span></p>
 </div>

 <!-- Heading 层级 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">Heading 层级</p>
 <div class="mb-[var(--spacer-16)] flex flex-col gap-[var(--spacer-8)] rounded-[var(--radius-card-large)] bg-[var(--bg-white)] p-[var(--spacer-16)] border border-[var(--border-neutral-l1)]">
 <p class="text-heading-display font-heading font-semibold text-text leading-tight">Display — 52px</p>
 <p class="text-heading-display-sm font-heading font-semibold text-text leading-tight">Display SM — 40px</p>
 <p class="text-heading-3xl font-heading font-semibold text-text">3XL — 32px</p>
 <p class="text-heading-2xl font-heading font-semibold text-text">2XL — 28px</p>
 <p class="text-heading-xl font-heading font-semibold text-text">XL — 24px</p>
 <p class="text-heading-lg font-heading font-semibold text-text">LG — 22px</p>
 <p class="text-heading-md font-heading font-semibold text-text">MD — 20px</p>
 <p class="text-heading-sm font-heading font-semibold text-text">SM — 16px</p>
 <p class="text-heading-xs font-heading font-semibold text-text">XS — 13px</p>
 <p class="text-heading-2xs font-heading font-semibold text-text">2XS — 12px</p>
 <p class="text-heading-3xs font-heading font-semibold text-text">3XS — 11px</p>
 </div>

 <!-- Body 层级 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">Body 层级</p>
 <div class="flex flex-col gap-[var(--spacer-8)] rounded-[var(--radius-card-large)] bg-[var(--bg-white)] p-[var(--spacer-16)] border border-[var(--border-neutral-l1)]">
 <p class="text-body-lg text-text">Body LG — 18px 正文大字</p>
 <p class="text-body-base text-text">Body Base — 14px 正文默认 text-default</p>
 <p class="text-body-base text-text-secondary">Body Base — 14px 正文次要 text-secondary</p>
 <p class="text-body-base text-text-tertiary">Body Base — 14px 正文辅助 text-tertiary</p>
 <p class="text-body-md text-text-tertiary">Body MD — 12px</p>
 <p class="text-body-sm text-text-tertiary">Body SM — 11px 小字说明</p>
 <p class="text-body-xs text-text-tertiary">Body XS — 10px 极小标注</p>
 <p class="text-body-base text-text-disabled">Text Disabled — 禁用文字</p>
 <div class="h-px bg-[var(--border-neutral-l1)]" />
 <p class="text-body-base-strong font-medium text-text">Body Base Strong — 14px 500weight</p>
 <p class="text-body-md-strong font-medium text-text">Body MD Strong — 12px 500weight</p>
 <p class="text-body-sm-strong font-medium text-text">Body SM Strong — 11px 500weight</p>
 <p class="text-body-xs-strong font-medium text-text">Body XS Strong — 10px 500weight</p>
 </div>
 </section>

 <!-- ── 1.3 圆角·间距·阴影 ── -->
 <section :id="'tokens-spacing'" class="px-[var(--spacer-16)] py-[var(--spacer-16)]">
 <h2 class="mb-[var(--spacer-12)] text-heading-sm font-semibold text-text">圆角 · 间距 · 阴影</h2>

 <!-- 圆角 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">圆角令牌</p>
 <div class="mb-[var(--spacer-16)] flex flex-wrap gap-[var(--spacer-12)]">
 <div v-for="r in ['xs','sm','md','lg','xl','card-medium','card-soft','card-large']" :key="r" class="flex flex-col items-center gap-[var(--spacer-4)]">
 <div class="h-12 w-12 border-2 border-[var(--border-brand)] bg-[var(--bg-white)]" :style="{ borderRadius: `var(--radius-${r})` }" />
 <span class="text-body-xs text-text-tertiary">{{ r }}</span>
 </div>
 <div class="flex flex-col items-center gap-[var(--spacer-4)]">
 <div class="h-12 w-12 rounded-full border-2 border-[var(--border-brand)] bg-[var(--bg-white)]" />
 <span class="text-body-xs text-text-tertiary">full</span>
 </div>
 <div class="flex flex-col items-center gap-[var(--spacer-4)]">
 <div class="h-12 w-20 border-2 border-[var(--border-brand)] bg-[var(--bg-white)]" style="border-radius: var(--radius-pill)" />
 <span class="text-body-xs text-text-tertiary">pill</span>
 </div>
 </div>

 <!-- 间距 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">间距令牌 spacer</p>
 <div class="mb-[var(--spacer-16)] flex flex-col gap-[var(--spacer-8)]">
 <div v-for="s in [2,3,4,6,8,10,12,16,20,24,32,40,48,64]" :key="s" class="flex items-center gap-[var(--spacer-8)]">
 <span class="w-12 text-right text-body-xs text-text-tertiary tabular-nums">{{ s }}px</span>
 <div class="h-3 rounded-[var(--radius-sm)] bg-[var(--bg-brand)]" :style="{ width: `${s * 2}px` }" />
 </div>
 </div>

 <!-- 阴影 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">阴影令牌</p>
 <div class="flex flex-wrap gap-[var(--spacer-16)]">
 <div v-for="s in ['xs','sm','md','lg','xl','brand']" :key="s" class="flex flex-col items-center gap-[var(--spacer-8)]">
 <div class="h-14 w-14 rounded-[var(--radius-md)] bg-[var(--bg-white)]" :style="{ boxShadow: `var(--shadow-${s})` }" />
 <span class="text-body-xs text-text-tertiary">{{ s }}</span>
 </div>
 </div>
 </section>

 <!-- ── 1.4 系统令牌 ── -->
 <section :id="'tokens-system'" class="px-[var(--spacer-16)] py-[var(--spacer-16)] bg-[var(--bg-base-default)]">
 <h2 class="mb-[var(--spacer-12)] text-heading-sm font-semibold text-text">系统令牌</h2>

 <!-- 图标尺寸 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">图标尺寸 icon-size</p>
 <div class="mb-[var(--spacer-16)] flex flex-wrap items-end gap-[var(--spacer-12)]">
 <div v-for="sz in [12,14,16,20,24,32,48]" :key="sz" class="flex flex-col items-center gap-[var(--spacer-4)]">
 <div class="rounded-[var(--radius-sm)] bg-[var(--accent-teal)]" :style="{ width: `${sz}px`, height: `${sz}px` }" />
 <span class="text-body-xs text-text-tertiary tabular-nums">{{ sz }}</span>
 </div>
 </div>

 <!-- z-index 层级 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">z-index 层级</p>
 <div class="mb-[var(--spacer-16)] flex flex-col gap-[var(--spacer-4)]">
 <div v-for="z in ['base','dropdown','sticky','fixed','modal-backdrop','modal','popover','toast','tooltip','notification']" :key="z" class="flex items-center gap-[var(--spacer-8)]">
 <span class="w-28 text-right text-body-xs text-text-tertiary">{{ z }}</span>
 <div class="h-4 rounded-[var(--radius-sm)] bg-[var(--bg-brand-light)]" :style="{ width: `calc(var(--z-${z}) / 1800 * 100%)` }" />
 <span class="text-body-xs text-text-tertiary tabular-nums">{{ z === 'base' ? '0' : '' }}</span>
 </div>
 </div>

 <!-- 焦点环 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">焦点环（无障碍）</p>
 <div class="mb-[var(--spacer-16)] flex gap-[var(--spacer-12)]">
 <button type="button" class="rounded-[var(--radius-md)] bg-[var(--bg-white)] px-[var(--spacer-16)] py-[var(--spacer-8)] text-body-sm text-text-secondary border border-[var(--border-neutral-l1)]">Tab 到这里看焦点环</button>
 <button type="button" class="rounded-[var(--radius-md)] bg-[var(--bg-brand)] px-[var(--spacer-16)] py-[var(--spacer-8)] text-body-sm text-onbrand">Tab 到这里</button>
 </div>

 <!-- 透明度 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">透明度</p>
 <div class="flex gap-[var(--spacer-12)]">
 <div class="flex flex-col items-center gap-[var(--spacer-4)]">
 <div class="h-10 w-16 rounded-[var(--radius-md)] bg-[var(--bg-brand)]" style="opacity: var(--opacity-disabled)" />
 <span class="text-body-xs text-text-tertiary">disabled</span>
 </div>
 <div class="flex flex-col items-center gap-[var(--spacer-4)]">
 <div class="h-10 w-16 rounded-[var(--radius-md)] bg-[var(--bg-brand)]" style="opacity: var(--opacity-overlay)" />
 <span class="text-body-xs text-text-tertiary">overlay</span>
 </div>
 <div class="flex flex-col items-center gap-[var(--spacer-4)]">
 <div class="h-10 w-16 rounded-[var(--radius-md)] bg-[var(--bg-brand)]" style="opacity: var(--opacity-readonly)" />
 <span class="text-body-xs text-text-tertiary">readonly</span>
 </div>
 </div>

 <!-- 控件令牌 -->
 <p class="mt-[var(--spacer-16)] mb-[var(--spacer-8)] text-body-sm text-text-tertiary">控件令牌 ds-control</p>
 <div class="flex flex-col gap-[var(--spacer-8)]">
 <div class="flex items-center gap-[var(--spacer-8)]">
 <span class="w-24 text-right text-body-xs text-text-tertiary">height-sm</span>
 <div class="w-24 rounded-[var(--ds-control-radius-sm)] border border-[var(--border-brand)] flex items-center justify-center text-body-xs text-text-tertiary" style="height: var(--ds-control-height-sm)">32px</div>
 </div>
 <div class="flex items-center gap-[var(--spacer-8)]">
 <span class="w-24 text-right text-body-xs text-text-tertiary">height-md</span>
 <div class="w-24 rounded-[var(--ds-control-radius-md)] border border-[var(--border-brand)] flex items-center justify-center text-body-xs text-text-tertiary" style="height: var(--ds-control-height-md)">44px</div>
 </div>
 <div class="flex items-center gap-[var(--spacer-8)]">
 <span class="w-24 text-right text-body-xs text-text-tertiary">height-lg</span>
 <div class="w-24 rounded-[var(--ds-control-radius-lg)] border border-[var(--border-brand)] flex items-center justify-center text-body-xs text-text-tertiary" style="height: var(--ds-control-height-lg)">48px</div>
 </div>
 </div>

 <!-- 动效 -->
 <p class="mt-[var(--spacer-16)] mb-[var(--spacer-8)] text-body-sm text-text-tertiary">动效令牌</p>
 <div class="flex flex-col gap-[var(--spacer-4)] text-body-xs text-text-tertiary">
 <p>duration-fast: 150ms / duration-normal: 250ms / duration-slow: 350ms</p>
 <p>ease-out: cubic-bezier(0.16, 1, 0.3, 1) / ease-in-out: cubic-bezier(0.4, 0, 0.2, 1)</p>
 <p>micro-duration: 100ms / hover-scale: 1.02 / press-scale: 0.97</p>
 </div>
 </section>

 <!-- ── 1.5 AI-Native 令牌 ── -->
 <section :id="'tokens-ai'" class="px-[var(--spacer-16)] py-[var(--spacer-16)]">
 <h2 class="mb-[var(--spacer-12)] text-heading-sm font-semibold text-text">AI-Native 令牌</h2>

 <!-- 气泡配色 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">对话气泡</p>
 <div class="mb-[var(--spacer-16)] flex flex-col gap-[var(--spacer-12)]">
 <div class="ml-auto max-w-[75%] rounded-[var(--radius-card-large)] rounded-br-[var(--radius-xs)] p-[var(--spacer-12)] text-body-base" style="background: var(--user-bubble-bg); color: var(--user-bubble-text)">
 用户气泡 — user-bubble-bg / user-bubble-text
 </div>
 <div class="max-w-[75%] rounded-[var(--radius-card-large)] rounded-bl-[var(--radius-xs)] border p-[var(--spacer-12)] text-body-base" style="background: var(--ai-bubble-bg); color: var(--ai-bubble-text); border-color: var(--ai-bubble-border)">
 AI 气泡 — ai-bubble-bg / ai-bubble-text / ai-bubble-border
 </div>
 </div>

 <!-- 输入框 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">AI 输入框</p>
 <div class="mb-[var(--spacer-16)] flex items-center gap-[var(--spacer-8)] rounded-full border border-[var(--border-neutral-l1)] bg-[var(--bg-white)] px-[var(--spacer-16)]" style="height: var(--ai-input-height)">
 <span class="text-body-sm text-text-tertiary">ai-input-height: 48px / ai-input-radius: full</span>
 </div>

 <!-- 打字指示器 -->
 <p class="mb-[var(--spacer-8)] text-body-sm text-text-tertiary">打字指示器 dots</p>
 <div class="flex items-center gap-[var(--spacer-4)]">
 <div class="rounded-full bg-[var(--bg-brand)]" style="width: var(--typing-dot-size); height: var(--typing-dot-size)" />
 <div class="rounded-full bg-[var(--bg-brand)]" style="width: var(--typing-dot-size); height: var(--typing-dot-size); opacity: 0.6" />
 <div class="rounded-full bg-[var(--bg-brand)]" style="width: var(--typing-dot-size); height: var(--typing-dot-size); opacity: 0.3" />
 <span class="ml-[var(--spacer-4)] text-body-xs text-text-tertiary">typing-dot-size: 8px</span>
 </div>
 </section>
</template>
