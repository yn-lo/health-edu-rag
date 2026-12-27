<script setup lang="ts">
import { ref } from 'vue'
import { Bookmark, BookmarkCheck, X } from '@lucide/vue'
import { DsPopup } from '@/shared/components'
import { useReadingList } from '@/chat/composables/useReadingList'

const { list, bookmark, owner } = useReadingList()
const show = ref(false)
</script>

<template>
  <button class="care-link care-saved" aria-label="我的收藏" @click="show = true"><Bookmark :size="20" /><span>我的收藏</span></button>
  <DsPopup v-if="show" v-model:show="show">
    <section class="care-sheet" role="dialog" aria-label="我的收藏">
      <div class="care-between">
        <h2>我的收藏</h2>
        <button class="care-icon" aria-label="关闭收藏" @click="show = false"><X :size="21" /></button>
      </div>
      <p class="care-muted">{{ owner ? '仅在本机当前账号可见' : '访客收藏在关闭此标签页后清空' }}</p>
      <p v-if="!list.bookmarks.length" class="care-empty">打开文章，点「收藏」即可在这里查看。</p>
      <div v-for="item in list.bookmarks" :key="item.id" class="care-option">
        <RouterLink :to="{ name: 'wiki-article', params: { id: item.id } }">
          {{ item.title }}<small class="block care-muted">{{ item.department_name }}</small>
        </RouterLink>
        <button class="care-icon" :aria-label="'取消收藏' + item.title" @click="bookmark(item)"><BookmarkCheck :size="21" /></button>
      </div>
    </section>
  </DsPopup>
</template>
