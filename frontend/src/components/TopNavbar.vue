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
      <div style="display: flex; align-items: center; gap: 12px;">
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
          v-if="!isHttps"
          size="small"
          color="warning"
          outline
          style="font-weight: 600;"
        >
          <ShieldAlert :size="13" style="margin-right: 4px;" />
          HTTP 明文模式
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
          <va-dropdown
            v-model="accountMenuOpen"
            placement="bottom-end"
            :offset="[8, 0]"
          >
            <template #anchor>
              <va-button preset="secondary" size="small" class="trans-account-trigger">
                <UserCheck :size="15" style="color: var(--trans-primary);" />
                <span class="trans-account-trigger__name">{{ user.username }}</span>
                <va-badge
                  v-if="user.role === 'super_admin'"
                  text="超管"
                  color="primary"
                />
                <ChevronDown :size="14" class="trans-account-trigger__chevron" />
              </va-button>
            </template>
            <va-dropdown-content class="trans-account-dropdown">
              <div class="trans-account-header">
                <div class="trans-account-header__name">{{ user.username }}</div>
                <div class="trans-account-header__role">
                  {{ user.role === 'super_admin' ? '超级管理员' : '普通用户' }}
                </div>
              </div>
              <div class="trans-account-divider" />
              <div class="trans-account-actions">
                <button
                  type="button"
                  class="trans-account-item"
                  @click="handleOpenPassword"
                >
                  <KeyRound :size="15" />
                  <span>修改密码</span>
                </button>
                <button
                  type="button"
                  class="trans-account-item trans-account-item--danger"
                  @click="handleLogout"
                >
                  <LogOut :size="15" />
                  <span>退出登录</span>
                </button>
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
import { computed, ref } from 'vue'
import { PanelLeft, ShieldAlert, Sun, Moon, UserCheck, ChevronDown, KeyRound, LogOut, LogIn, UploadCloud } from 'lucide-vue-next'
import type { UserInfo } from '../api/client'
import { useUploadManager } from '../composables/useUploadManager'
import { formatSpeed } from '../utils/format'

defineProps<{
  user: UserInfo | null
  isDark: boolean
}>()

const emit = defineEmits<{
  (e: 'toggle-sidebar'): void
  (e: 'toggle-theme'): void
  (e: 'open-login'): void
  (e: 'open-password'): void
  (e: 'logout'): void
  (e: 'go-home'): void
  (e: 'jump-to-upload', folderId: number | null): void
}>()

const accountMenuOpen = ref(false)

function handleOpenPassword() {
  accountMenuOpen.value = false
  emit('open-password')
}

function handleLogout() {
  accountMenuOpen.value = false
  emit('logout')
}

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

<style scoped>
.trans-account-trigger :deep(.va-button__content) {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.trans-account-trigger__name {
  max-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.trans-account-trigger__chevron {
  color: var(--trans-text-secondary);
  margin-left: 2px;
}
</style>

<style>
.va-dropdown__content.trans-account-dropdown {
  min-width: 204px;
  padding: 6px 0 !important;
  border-radius: 10px !important;
  border: 1px solid var(--trans-border) !important;
  background: var(--trans-bg-surface) !important;
  box-shadow: 0 10px 28px rgba(41, 40, 36, 0.14) !important;
}

.trans-account-header {
  padding: 10px 16px;
}

.trans-account-header__name {
  font-size: 14px;
  font-weight: 600;
  color: var(--trans-text-primary);
  line-height: 1.35;
  word-break: break-all;
}

.trans-account-header__role {
  margin-top: 2px;
  font-size: 12px;
  color: var(--trans-text-secondary);
  line-height: 1.3;
}

.trans-account-divider {
  height: 1px;
  margin: 4px 0;
  background-color: var(--trans-border);
}

.trans-account-actions {
  display: flex;
  flex-direction: column;
  padding: 2px 0;
}

.trans-account-item {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  box-sizing: border-box;
  padding: 10px 16px;
  border: none;
  background: transparent;
  color: var(--trans-text-primary);
  font-size: 14px;
  font-weight: 400;
  line-height: 1.4;
  text-align: left;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.trans-account-item:hover {
  background-color: var(--trans-sidebar-hover);
  color: var(--trans-primary);
}

.trans-account-item--danger {
  color: var(--trans-danger);
}

.trans-account-item--danger:hover {
  background-color: rgba(220, 38, 38, 0.08);
  color: var(--trans-danger);
}
</style>
