<script setup lang="ts">
/**
 * 品牌配置 — 单例 GET/PUT（仅超级管理员）
 * API: configApi.getBrandConfig / updateBrandConfig
 * Logo / favicon 复用知识库图片上传（wikiApi.uploadArticleImage → /uploads/{name}），避免重复上传链路
 */
import { ref, reactive, computed, onMounted } from 'vue'
import { useDsToast } from '@/shared/composables'
import SettingsPage from '@/staff/components/SettingsPage.vue'
import { configApi, wikiApi, BRAND_LIMITS } from '@/shared'
import { errmsg } from '@/shared/api/client'
import { useBrandStore } from '@/stores/brand'
import type { BrandConfig as BrandConfigData, BrandConfigUpdateRequest } from '@/shared'
import logoFallback from '@/assets/images/health-edu-rag-logo.svg'

const { showSuccessToast, showFailToast } = useDsToast()
const brandStore = useBrandStore()

const loading = ref(true)
const loaded = ref(false)
const saving = ref(false)
const uploading = ref(false)
const updated_at = ref('')

const form = reactive({
  name: '',
  wordmark: '',
  org_name: '',
  slogan: '',
  site_url: '',
  site_title: '',
  logo_url: '',
  favicon_url: '',
})

const identityFields = [
  { key: 'name', label: '品牌名称', hint: '显示在 Logo 旁，留空使用默认名称。' },
  { key: 'wordmark', label: '品牌字标', hint: '显示在登录、注册和关于我们页面。' },
  { key: 'org_name', label: '单位名称', hint: '用于机构署名，留空则隐藏。' },
  { key: 'slogan', label: '系统标语', hint: '用于登录页和关于我们页面，可输入 \\n 换行。' },
  { key: 'site_title', label: '站点标题', hint: '显示在患者端和医护端的浏览器标签上。' },
] as const

const logoPreview = computed(() => form.logo_url || logoFallback)

/** URL 校验：空串允许（回退默认），否则须为站内路径或 http(s) 地址（与后端一致，拒绝伪协议）。 */
function isInvalidUrl(v: string): boolean {
  if (!v) return false
  return !(v.startsWith('/') || v.startsWith('http://') || v.startsWith('https://'))
}

const errors = computed<Record<string, string>>(() => {
  const e: Record<string, string> = {}
  if (form.name.length > BRAND_LIMITS.name) e.name = `不能超过 ${BRAND_LIMITS.name} 字符`
  if (form.wordmark.length > BRAND_LIMITS.wordmark) e.wordmark = `不能超过 ${BRAND_LIMITS.wordmark} 字符`
  if (form.org_name.length > BRAND_LIMITS.org_name) e.org_name = `不能超过 ${BRAND_LIMITS.org_name} 字符`
  if (form.slogan.length > BRAND_LIMITS.slogan) e.slogan = `不能超过 ${BRAND_LIMITS.slogan} 字符`
  if (form.site_url && !/^https?:\/\//.test(form.site_url)) e.site_url = '须为 http(s) 绝对地址'
  if (form.site_title.length > BRAND_LIMITS.site_title) e.site_title = `不能超过 ${BRAND_LIMITS.site_title} 字符`
  if (isInvalidUrl(form.logo_url)) e.logo_url = '须为站内路径（/uploads/…）或 http(s) 地址'
  if (isInvalidUrl(form.favicon_url)) e.favicon_url = '须为站内路径（/uploads/…）或 http(s) 地址'
  return e
})

const hasError = computed(() => Object.keys(errors.value).length > 0)

async function load() {
  loaded.value = false
  loading.value = true
  try {
    const c: BrandConfigData = await configApi.getBrandConfig()
    form.name = c.name
    form.wordmark = c.wordmark
    form.org_name = c.org_name
    form.slogan = c.slogan
    form.site_url = c.site_url
    form.site_title = c.site_title
    form.logo_url = c.logo_url
    form.favicon_url = c.favicon_url
    updated_at.value = c.updated_at
    loaded.value = true
  } catch (e) {
    showFailToast(errmsg(e, '加载失败'))
  } finally {
    loading.value = false
  }
}

/** 复用知识库图片上传接口，成功后将返回的 url 回填到指定字段。 */
async function uploadImage(field: 'logo_url' | 'favicon_url', file: File) {
  uploading.value = true
  try {
    const res = await wikiApi.uploadArticleImage(file)
    form[field] = res.url
    showSuccessToast('上传成功')
  } catch (e) {
    showFailToast(errmsg(e, '上传失败'))
  } finally {
    uploading.value = false
  }
}

function onPick(field: 'logo_url' | 'favicon_url', e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  if (file) void uploadImage(field, file)
  input.value = ''
}

async function save() {
  if (hasError.value) {
    showFailToast('请先修正表单错误')
    return
  }
  saving.value = true
  try {
    const patch: BrandConfigUpdateRequest = { ...form }
    const c = await configApi.updateBrandConfig(patch)
    updated_at.value = c.updated_at
    // 同步全局 store：同标签页即时刷新 Logo / 品牌名 / 标题（无需刷新页面）
    brandStore.setBrand(c)
    showSuccessToast('已保存')
  } catch (e) {
    showFailToast(errmsg(e, '保存失败'))
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>

<template>
  <SettingsPage title="医院品牌" :loading="loading" :loaded="loaded" :updated-at="updated_at" :saving="saving" :disabled="hasError || uploading" @retry="load" @save="save">
    <section class="staff-panel staff-brand-preview">
      <div class="staff-feature">
        <img :src="logoPreview" alt="品牌预览">
        <div class="min-w-0">
          <p>{{ form.org_name || '品牌预览' }}</p>
          <h2>{{ form.name || form.wordmark }}</h2>
          <p v-if="form.slogan" class="whitespace-pre-line">{{ form.slogan.replace(/\\n/g, '\n') }}</p>
        </div>
      </div>
      <p class="staff-meta">保存后同步更新患者端和医护端</p>
    </section>
    <section>
      <h2>品牌信息</h2>
      <div class="staff-panel staff-form">
        <label v-for="field in identityFields" :key="field.key">
          <span class="staff-field-label">
            {{ field.label }}
            <small>{{ form[field.key].length }} / {{ BRAND_LIMITS[field.key] }}</small>
          </span>
          <input v-model="form[field.key]" class="ds-input" :placeholder="field.label">
          <span v-if="errors[field.key]" class="ds-field-error">{{ errors[field.key] }}</span>
          <span v-else class="staff-meta">{{ field.hint }}</span>
        </label>
        <label>
          <span class="staff-field-label">官网链接</span>
          <input v-model="form.site_url" class="ds-input" placeholder="https://www.example.com">
          <span v-if="errors.site_url" class="ds-field-error">{{ errors.site_url }}</span>
          <span v-else class="staff-meta">显示在关于我们页面，留空则隐藏。</span>
        </label>
      </div>
    </section>
    <section>
      <h2>品牌图标</h2>
      <div class="staff-panel staff-form">
        <div>
          <label for="logo-url" class="staff-field-label">Logo 图片 <small>最大 5 MB</small></label>
          <div class="mb-3 flex items-center gap-3">
            <img :src="logoPreview" alt="Logo 预览" class="h-16 w-16 rounded-xl object-contain">
            <label class="ds-btn ds-btn--secondary">
              {{ uploading ? '上传中…' : '上传图片' }}
              <input type="file" accept="image/png,image/jpeg,image/webp,image/gif" class="hidden" :disabled="uploading" @change="onPick('logo_url', $event)">
            </label>
          </div>
          <input id="logo-url" v-model="form.logo_url" class="ds-input" placeholder="图片地址，留空使用默认 Logo">
          <p v-if="errors.logo_url" class="ds-field-error">{{ errors.logo_url }}</p>
          <p v-else class="staff-meta">建议使用正方形透明背景 PNG。</p>
        </div>
        <div>
          <label for="favicon-url" class="staff-field-label">浏览器图标</label>
          <div class="mb-3 flex items-center gap-3">
            <img v-if="form.favicon_url" :src="form.favicon_url" alt="浏览器图标预览" class="h-8 w-8 object-contain">
            <label class="ds-btn ds-btn--secondary">
              上传图片
              <input type="file" accept="image/png,image/jpeg,image/webp,image/gif" class="hidden" :disabled="uploading" @change="onPick('favicon_url', $event)">
            </label>
          </div>
          <input id="favicon-url" v-model="form.favicon_url" class="ds-input" placeholder="图标地址，留空使用品牌 Logo">
          <p v-if="errors.favicon_url" class="ds-field-error">{{ errors.favicon_url }}</p>
        </div>
      </div>
    </section>
  </SettingsPage>
</template>
