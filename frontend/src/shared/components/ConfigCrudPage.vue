<script setup lang="ts">
/**
 * ConfigCrudPage — 配置 CRUD 列表页公共脚手架
 * 消除 SensitiveWord / SafetyRule / Department / Account 配置页的平行重复（jscpd clone）：
 * main 外壳 / AppHeader / 统计行 / 搜索框 / 列表区(含空态) / 编辑弹窗壳(含底部按钮)。
 * 页面只通过 props + 插槽提供差异：筛选(#toolbar)、头部备注(#header-note)、列表项(默认槽)、表单(#form)。
 */
import type { Component } from 'vue'
import AppHeader from './AppHeader.vue'
import DsPopup from './DsPopup.vue'
import StatRow from './StatRow.vue'
import DsSearchBox from './DsSearchBox.vue'

type Stat = { value: number | string; label: string }

withDefaults(defineProps<{
  title: string
  stats?: Stat[]
  search: string
  searchPlaceholder?: string
  listCount: number
  loading?: boolean
  failed?: boolean
  emptyTitle?: string
  emptyDesc?: string
  /** 空态图标（lucide 组件） */
  emptyIcon?: Component
  createLabel?: string
  editorShow?: boolean
  editorTitle?: string
  saveLabel?: string
}>(), {
  stats: () => [],
  searchPlaceholder: '搜索',
  loading: false,
  emptyTitle: '暂无数据',
  emptyDesc: '',
  emptyIcon: undefined,
  createLabel: '新建',
  editorShow: false,
  editorTitle: '',
  saveLabel: '保存',
})

const emit = defineEmits<{
  (e: 'update:search', v: string): void
  (e: 'create'): void
  (e: 'retry'): void
  (e: 'back'): void
  (e: 'save'): void
  (e: 'cancel'): void
  (e: 'update:editorShow', v: boolean): void
}>()

defineSlots<{
  /** 列表项（默认槽，渲染于 ds-list 内），空态时隐藏 */
  default?(): unknown
  /** 搜索框上方的备注/说明（可选） */
  'header-note'?(): unknown
  /** 搜索框旁的筛选控件（可选，如下拉框/筛选区） */
  toolbar?(): unknown
  pager?(): unknown
  /** 编辑弹窗表单主体 */
  form?(): unknown
}>()
</script>

<template>
 <main class="staff-page">
  <AppHeader :title="title" show-create @create="emit('create')" @back="emit('back')" />
  <div class="staff-content">
   <slot name="header-note" />
   <div class="staff-search">
    <DsSearchBox :model-value="search" :placeholder="searchPlaceholder" @update:model-value="emit('update:search', $event)" />
    <slot name="toolbar" />
   </div>
   <StatRow v-if="!loading && !failed && stats.length" :stats="stats" />
   <div v-if="loading" class="staff-state">加载中…</div>
   <div v-else-if="failed" class="staff-state" role="alert">
    列表加载失败
    <button class="ds-btn ds-btn--secondary" @click="emit('retry')">重新加载</button>
   </div>
   <div v-else-if="listCount > 0" class="ds-list rounded-[var(--radius-card-large)] bg-[var(--bg-base-default)] overflow-hidden">
    <slot />
   </div>
   <div v-else class="flex flex-col items-center py-[var(--spacer-48)]">
    <div class="flex h-[56px] w-[56px] items-center justify-center rounded-[var(--radius-full)] bg-[var(--bg-brand-light)]">
     <component :is="emptyIcon" v-if="emptyIcon" class="h-6 w-6 text-icon-brand" />
    </div>
    <p class="mt-[var(--spacer-16)] text-heading-sm font-semibold text-text">{{ search ? '未找到匹配项' : emptyTitle }}</p>
    <p v-if="!search && emptyDesc" class="mt-[var(--spacer-4)] text-body-sm text-text-tertiary">{{ emptyDesc }}</p>
    <button v-if="!search" type="button" class="ds-btn ds-btn--primary ds-btn--sm mt-[var(--spacer-16)]" @click="emit('create')">{{ createLabel }}</button>
   </div>
   <slot name="pager" />
  </div>

  <DsPopup :show="editorShow" @update:show="v => emit('update:editorShow', v)">
   <div class="staff-sheet" role="dialog" :aria-label="editorTitle" :inert="!editorShow">
    <h3 class="mb-[var(--spacer-16)] text-heading-sm font-semibold text-text">{{ editorTitle }}</h3>
    <slot name="form" />
    <div class="staff-commit">
     <button type="button" class="ds-btn ds-btn--secondary ds-btn--block" @click="emit('cancel')">取消</button>
     <button type="button" class="ds-btn ds-btn--primary ds-btn--block" @click="emit('save')">{{ saveLabel }}</button>
    </div>
   </div>
  </DsPopup>
 </main>
</template>