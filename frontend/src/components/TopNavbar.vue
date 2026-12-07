<template>
  <va-navbar class="h-14 px-4" style="height: 56px; padding: 0 16px;">
    <template #left>
      <div style="display: flex; align-items: center; gap: 10px;">
        <va-button
          preset="secondary"
          size="small"
          aria-label="切换侧边栏"
          @click="$emit('toggle-sidebar')"
        >
          <PanelLeft :size="18" />
        </va-button>
        <div style="display: flex; align-items: baseline; gap: 8px; cursor: pointer;" @click="$emit('go-home')">
          <span style="font-size: 18px; font-weight: 800; letter-spacing: 0.14em; color: var(--trans-primary);">
            TRANS
          </span>
          <span style="font-size: 11px; font-weight: 600; color: var(--trans-text-secondary); letter-spacing: 0.04em;">
            LAN VAULT
          </span>
        </div>
      </div>
    </template>

    <template #right>
      <div style="display: flex; align-items: center; gap: 10px;">
        <va-chip
          v-if="uploadSummary.totalCount > 0"
          size="small"
          :color="uploadCapsuleColor"
          outline
          style="font-weight: 600; cursor: pointer;"
          class="tabular-nums"
          title="点击跳转到对应上传目录"
          @click="$emit('jump-to-upload', uploadSummary.targetFolderId)"
        >
          <UploadCloud :size="13" style="margin-right: 4px;" />
          {{ uploadCapsuleText }}
        </va-chip>

        <va-chip
          size="small"
          :color="isHttps ? 'success' : 'warning'"
          outline
          style="font-weight: 600;"
        >
          <ShieldCheck v-if="isHttps" :size="13" style="margin-right: 4px;" />
          <ShieldAlert v-else :size="13" style="margin-right: 4px;" />
          {{ isHttps ? 'HTTPS 已加密' : 'HTTP 明文模式' }}
        </va-chip>

        <va-button
          preset="secondary"
          size="small"
          :title="isDark ? '切换暖米纸护眼模式' : '切换深色护眼模式'"
          @click="$emit('toggle-theme')"
        >
          <Sun v-if="isDark" :size="17" />
          <Moon v-else :size="17" />
        </va-button>

        <template v-if="user">
          <va-dropdown placement="bottom-end">
            <template #anchor>
              <va-button preset="secondary" size="small">
                <UserCheck :size="15" style="margin-right: 6px; color: var(--trans-primary);" />
                <span>{{ user.username }}</span>
                <va-badge
                  v-if="user.role === 'super_admin'"
                  text="超管"
                  color="primary"
                  style="margin-left: 6px;"
                />
              </va-button>
            </template>
            <va-dropdown-content style="min-width: 170px; padding: 6px;">
              <div style="display: flex; flex-direction: column; gap: 4px;">
                <va-button preset="plain" size="small" style="justify-content: flex-start;" @click="$emit('open-password')">
                  <KeyRound :size="14" style="margin-right: 8px;" /> 修改密码
                </va-button>
                <va-button preset="plain" size="small" color="danger" style="justify-content: flex-start;" @click="$emit('logout')">
                  <LogOut :size="14" style="margin-right: 8px;" /> 退出登录
                </va-button>
              </div>
            </va-dropdown-content>
          </va-dropdown>
        </template>
        <template v-else>
          <va-button color="primary" size="small" @click="$emit('open-login')">
            <LogIn :size="15" style="margin-right: 6px;" />
            登录账号
          </va-button>
        </template>
      </div>
    </template>
  </va-navbar>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { PanelLeft, ShieldCheck, ShieldAlert, Sun, Moon, UserCheck, KeyRound, LogOut, LogIn, UploadCloud } from 'lucide-vue-next'
import type { UserInfo } from '../api/client'
import { useUploadManager } from '../composables/useUploadManager'
import { formatSpeed } from '../utils/format'

defineProps<{
  user: UserInfo | null
  isDark: boolean
}>()

defineEmits<{
  (e: 'toggle-sidebar'): void
  (e: 'toggle-theme'): void
  (e: 'open-login'): void
  (e: 'open-password'): void
  (e: 'logout'): void
  (e: 'go-home'): void
  (e: 'jump-to-upload', folderId: number | null): void
}>()

const { summary: uploadSummary } = useUploadManager()

const uploadCapsuleColor = computed(() => {
  if (uploadSummary.value.activeCount > 0) return 'primary'
  if (uploadSummary.value.errorCount > 0) return 'danger'
  return 'warning'
})

const uploadCapsuleText = computed(() => {
  const s = uploadSummary.value
  if (s.activeCount > 0) {
    const speedPart = s.totalSpeed > 0 ? ` · ${formatSpeed(s.totalSpeed)}` : ''
    return `上传中 ${s.activeCount} 项 · ${s.overallPct}%${speedPart}`
  }
  if (s.errorCount > 0) return `${s.errorCount} 个上传出错`
  if (s.pausedCount > 0) return `${s.pausedCount} 个任务已暂停`
  return `${s.interruptedCount} 个待续传任务`
})

const isHttps = computed(() => typeof window !== 'undefined' && window.location.protocol === 'https:')
</script>
