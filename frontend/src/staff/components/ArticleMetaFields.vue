<script setup lang="ts">
import { ChevronDown } from '@lucide/vue'
import { DsSwitchRow } from '@/shared/components'
import { CONTENT_RISK_OPTIONS } from '@/shared/constants/wiki'
import type { ContentRisk } from '@/shared'

const source = defineModel<string>('source', { required: true })
const applicablePopulation = defineModel<string>('applicablePopulation', { required: true })
const validUntil = defineModel<string>('validUntil', { required: true })
const contentRisk = defineModel<ContentRisk>('contentRisk', { required: true })
const allowReference = defineModel<boolean>('allowReference', { required: true })
</script>

<template>
  <div class="staff-form staff-panel">
    <label>
      <span class="staff-field-label">知识来源 <small>用于复审追溯与检索</small></span>
      <input v-model="source" class="ds-input" placeholder="填写指南或资料名称，可留空">
    </label>
    <label>
      <span class="staff-field-label">适用人群 <small>用于检索</small></span>
      <input v-model="applicablePopulation" class="ds-input" placeholder="如 高血压患者、孕产妇，可留空">
    </label>
    <div>
      <label for="valid-until" class="staff-field-label">有效期至 <small>到期后进入复审</small></label>
      <div class="flex gap-3">
        <input id="valid-until" v-model="validUntil" type="date" class="ds-input flex-1">
        <button v-if="validUntil" class="staff-link" @click="validUntil = ''">清空</button>
      </div>
    </div>
    <label>
      <span class="staff-field-label">内容风险等级</span>
      <span class="relative block">
        <select v-model="contentRisk" class="ds-select" aria-label="内容风险等级">
          <option v-for="opt in CONTENT_RISK_OPTIONS" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
        </select>
        <ChevronDown class="pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-icon-tertiary" :size="18" />
      </span>
      <small class="staff-meta">用药、检查准备和高风险护理等高风险内容逾期后会退出检索。</small>
    </label>
    <DsSwitchRow v-model="allowReference" label="允许跨科引用申请" hint="发布后，其他科室可申请引用，仍需本科室管理员审批。" />
  </div>
</template>
