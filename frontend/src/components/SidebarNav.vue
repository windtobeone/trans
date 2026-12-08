<template>
  <aside class="trans-sidebar-aside">
    <div style="overflow-y: auto; flex: 1; padding-bottom: 16px;">
      <div class="trans-section-label">目录空间</div>

      <div
        v-for="folder in folders"
        :key="folder.id"
        class="trans-sidebar-item"
        :class="{ active: activeView === 'files' && selectedFolderId === folder.id }"
        @click="$emit('select-folder', folder.id)"
      >
        <div style="display: flex; align-items: center; gap: 8px; min-width: 0;">
          <Globe v-if="folder.visibility === 'public'" :size="15" style="color: var(--trans-success); flex-shrink: 0;" />
          <Lock v-else :size="15" style="color: var(--trans-warning); flex-shrink: 0;" />
          <span style="overflow: hidden; text-overflow: ellipsis; white-space: nowrap;">
            {{ folder.name }}
          </span>
        </div>
        <span class="tabular-nums" style="font-size: 12px; color: var(--trans-text-secondary); flex-shrink: 0;">
          {{ folder.file_count }}
        </span>
      </div>

      <template v-if="isSuperAdmin">
        <div class="trans-section-label" style="margin-top: 12px;">管理控制台</div>

        <div
          class="trans-sidebar-item"
          :class="{ active: activeView === 'admin-users' }"
          @click="$emit('select-admin', 'admin-users')"
        >
          <div style="display: flex; align-items: center; gap: 8px;">
            <Users :size="16" />
            <span>用户与权限矩阵</span>
          </div>
        </div>

        <div
          class="trans-sidebar-item"
          :class="{ active: activeView === 'admin-folders' }"
          @click="$emit('select-admin', 'admin-folders')"
        >
          <div style="display: flex; align-items: center; gap: 8px;">
            <FolderCog :size="16" />
            <span>目录空间管理</span>
          </div>
        </div>

        <div
          class="trans-sidebar-item"
          :class="{ active: activeView === 'admin-storage' }"
          @click="$emit('select-admin', 'admin-storage')"
        >
          <div style="display: flex; align-items: center; gap: 8px;">
            <HardDrive :size="16" />
            <span>存储与分片治理</span>
          </div>
        </div>

        <div
          class="trans-sidebar-item"
          :class="{ active: activeView === 'admin-security' }"
          @click="$emit('select-admin', 'admin-security')"
        >
          <div style="display: flex; align-items: center; gap: 8px;">
            <ShieldCheck :size="16" />
            <span>安全策略</span>
          </div>
        </div>

        <div
          class="trans-sidebar-item"
          :class="{ active: activeView === 'admin-locks' }"
          @click="$emit('select-admin', 'admin-locks')"
        >
          <div style="display: flex; align-items: center; gap: 8px;">
            <ShieldAlert :size="16" />
            <span>锁定管理</span>
          </div>
          <span
            v-if="lockedCount > 0"
            class="tabular-nums"
            style="
              font-size: 11px;
              font-weight: 700;
              line-height: 16px;
              padding: 0 6px;
              border-radius: 999px;
              background: rgba(220, 38, 38, 0.14);
              color: var(--trans-danger);
            "
          >
            {{ lockedCount }}
          </span>
        </div>

        <div
          class="trans-sidebar-item"
          :class="{ active: activeView === 'admin-audit' }"
          @click="$emit('select-admin', 'admin-audit')"
        >
          <div style="display: flex; align-items: center; gap: 8px;">
            <FileText :size="16" />
            <span>审计日志</span>
          </div>
        </div>
      </template>
    </div>

    <div
      v-if="isSuperAdmin && diskUsage"
      style="padding: 12px 14px; border-top: 1px solid var(--trans-border); background: rgba(0,0,0,0.02);"
    >
      <div style="display: flex; justify-content: space-between; font-size: 12px; margin-bottom: 6px;">
        <span style="color: var(--trans-text-secondary);">存储可用空间</span>
        <span class="tabular-nums" :style="{ color: lowDisk ? 'var(--trans-danger)' : 'var(--trans-text-primary)', fontWeight: 600 }">
          {{ formatBytes(diskUsage.available_bytes) }}
        </span>
      </div>
      <va-progress-bar
        :model-value="usedPercent"
        :color="lowDisk ? 'danger' : 'primary'"
        size="small"
      />
      <div class="tabular-nums" style="font-size: 11px; color: var(--trans-text-secondary); margin-top: 5px;">
        总计 {{ formatBytes(diskUsage.total_bytes) }} · 阈值 {{ formatBytes(diskUsage.min_free_bytes) }}
      </div>
    </div>
  </aside>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { Globe, Lock, Users, FolderCog, HardDrive, ShieldCheck, ShieldAlert, FileText } from 'lucide-vue-next'
import type { DiskUsage, FolderView } from '../api/client'
import { formatBytes } from '../utils/format'

const props = defineProps<{
  folders: FolderView[]
  selectedFolderId: number | null
  activeView: 'files' | 'admin-users' | 'admin-folders' | 'admin-storage' | 'admin-security' | 'admin-locks' | 'admin-audit'
  isSuperAdmin: boolean
  diskUsage: DiskUsage | null
  lockedCount: number
}>()

defineEmits<{
  (e: 'select-folder', folderId: number): void
  (e: 'select-admin', view: 'admin-users' | 'admin-folders' | 'admin-storage' | 'admin-security' | 'admin-locks' | 'admin-audit'): void
}>()

const usedPercent = computed(() => {
  if (!props.diskUsage || !props.diskUsage.total_bytes) return 0
  return Math.min(100, Math.round((props.diskUsage.used_bytes / props.diskUsage.total_bytes) * 100))
})

const lowDisk = computed(() => {
  if (!props.diskUsage) return false
  return props.diskUsage.available_bytes <= props.diskUsage.min_free_bytes * 1.5
})
</script>

<style scoped>
.trans-sidebar-aside {
  width: 250px;
  min-width: 250px;
  height: 100%;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  box-sizing: border-box;
  background-color: var(--trans-bg-sidebar);
  border-right: 1px solid var(--trans-border);
  color: var(--trans-text-primary);
}
</style>
