<template>
  <div style="display: flex; flex-direction: column; gap: 16px;">
    <!-- Tab switcher aligned with Vuestic ButtonToggle -->
    <va-card class="trans-card" style="padding: 14px 18px; display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 12px;">
      <div style="display: flex; align-items: center; gap: 10px;">
        <Shield :size="20" style="color: var(--trans-primary);" />
        <h2 style="margin: 0; font-size: 18px; font-weight: 700;">超级管理员控制台</h2>
      </div>
      <va-button-toggle
        :model-value="activeTab"
        :options="[
          { label: '用户与权限矩阵', value: 'admin-users' },
          { label: '目录空间管理', value: 'admin-folders' },
          { label: '存储与分片治理', value: 'admin-storage' },
        ]"
        color="primary"
        preset="secondary"
        border-color="primary"
        @update:model-value="$emit('update:activeTab', $event)"
      />
    </va-card>

    <!-- 1. Users & Permission Matrix -->
    <va-card v-if="activeTab === 'admin-users'" class="trans-card" style="padding: 18px;">
      <div style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 14px; flex-wrap: wrap; gap: 10px;">
        <div>
          <h3 style="margin: 0; font-size: 16px;">账号与目录权限管理</h3>
          <p style="margin: 4px 0 0; font-size: 12px; color: var(--trans-text-secondary);">
            可为普通用户精确分配各私有/公开目录的下载、上传、删除权限；未授权的私有目录对用户完全不可见。
          </p>
        </div>
        <va-button color="primary" @click="openCreateUser">
          <UserPlus :size="15" style="margin-right: 6px;" /> 新建用户
        </va-button>
      </div>

      <va-data-table :items="users" :columns="userColumns" :loading="loadingUsers" no-data-html="暂无用户">
        <template #cell(role)="{ rowData }">
          <va-badge
            :text="rowData.role === 'super_admin' ? '超级管理员' : '普通用户'"
            :color="rowData.role === 'super_admin' ? 'primary' : 'secondary'"
          />
        </template>
        <template #cell(is_active)="{ rowData }">
          <va-chip size="small" :color="rowData.is_active ? 'success' : 'danger'" outline>
            {{ rowData.is_active ? '启用中' : '已禁用' }}
          </va-chip>
        </template>
        <template #cell(permissions)="{ rowData }">
          <span v-if="rowData.role === 'super_admin'" style="font-size: 12px; color: var(--trans-primary); font-weight: 600;">
            全目录完全控制
          </span>
          <div v-else style="display: flex; flex-wrap: wrap; gap: 6px;">
            <va-chip
              v-for="p in rowData.permissions"
              :key="p.folder_id"
              size="small"
              outline
              color="info"
            >
              {{ p.folder_name || `#${p.folder_id}` }}:
              {{ [p.can_download ? '下' : '', p.can_upload ? '传' : '', p.can_delete ? '删' : ''].filter(Boolean).join('/') }}
            </va-chip>
            <span v-if="rowData.permissions.length === 0" style="font-size: 12px; color: var(--trans-text-secondary);">
              仅公开目录只读
            </span>
          </div>
        </template>
        <template #cell(actions)="{ rowData }">
          <div v-if="rowData.role !== 'super_admin'" style="display: flex; gap: 6px; justify-content: flex-end;">
            <va-button preset="secondary" size="small" @click="openEditUser(rowData)">
              编辑权限
            </va-button>
            <va-button
              preset="secondary"
              size="small"
              :color="rowData.is_active ? 'warning' : 'success'"
              @click="toggleUserActive(rowData)"
            >
              {{ rowData.is_active ? '禁用' : '启用' }}
            </va-button>
            <va-button preset="plain" size="small" color="danger" @click="removeUser(rowData)">
              <Trash2 :size="15" />
            </va-button>
          </div>
        </template>
      </va-data-table>
    </va-card>

    <!-- 2. Folders Management -->
    <va-card v-if="activeTab === 'admin-folders'" class="trans-card" style="padding: 18px;">
      <div style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 14px; flex-wrap: wrap; gap: 10px;">
        <div>
          <h3 style="margin: 0; font-size: 16px;">目录空间管理</h3>
          <p style="margin: 4px 0 0; font-size: 12px; color: var(--trans-text-secondary);">
            公开目录对局域网未登录访客默认可见且仅可下载；私有目录仅超级管理员与授权账号可见。
          </p>
        </div>
        <va-button color="primary" @click="openCreateFolder">
          <FolderPlus :size="15" style="margin-right: 6px;" /> 新建目录
        </va-button>
      </div>

      <va-data-table :items="folders" :columns="folderColumns">
        <template #cell(visibility)="{ rowData }">
          <va-chip size="small" :color="rowData.visibility === 'public' ? 'success' : 'warning'" outline>
            {{ rowData.visibility === 'public' ? '公开 (Public)' : '私有 (Private)' }}
          </va-chip>
        </template>
        <template #cell(file_count)="{ rowData }">
          <span class="tabular-nums">{{ rowData.file_count }}</span>
        </template>
        <template #cell(total_bytes)="{ rowData }">
          <span class="tabular-nums">{{ formatBytes(rowData.total_bytes) }}</span>
        </template>
        <template #cell(actions)="{ rowData }">
          <div style="display: flex; gap: 6px; justify-content: flex-end;">
            <va-button preset="secondary" size="small" @click="openEditFolder(rowData)">编辑</va-button>
            <va-button preset="plain" size="small" color="danger" @click="removeFolder(rowData)">
              <Trash2 :size="15" />
            </va-button>
          </div>
        </template>
      </va-data-table>
    </va-card>

    <!-- 3. Storage & Chunk GC -->
    <va-card v-if="activeTab === 'admin-storage'" class="trans-card" style="padding: 18px;">
      <div style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 16px; flex-wrap: wrap; gap: 10px;">
        <div>
          <h3 style="margin: 0; font-size: 16px;">存储水位与未完成分片治理</h3>
          <p style="margin: 4px 0 0; font-size: 12px; color: var(--trans-text-secondary);">
            单文件上限 20 GiB，采用 WriteAt 零双倍空间引擎；系统保留安全阈值以防宿主机磁盘打满。
          </p>
        </div>
        <div style="display: flex; gap: 8px;">
          <va-button preset="secondary" @click="loadStorageAndActive">刷新状态</va-button>
          <va-button color="warning" :loading="gcLoading" @click="runGC(false)">
            清理过期分片
          </va-button>
          <va-button color="danger" :loading="gcLoading" @click="runGC(true)">
            清理超 24h 停滞分片
          </va-button>
        </div>
      </div>

      <div v-if="storage" style="display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 12px; margin-bottom: 18px;">
        <div class="stat-box">
          <div class="stat-label">磁盘总容量 / 可用</div>
          <div class="stat-value tabular-nums">{{ formatBytes(storage.total_bytes) }} / {{ formatBytes(storage.available_bytes) }}</div>
        </div>
        <div class="stat-box">
          <div class="stat-label">安全保留阈值</div>
          <div class="stat-value tabular-nums">{{ formatBytes(storage.min_free_bytes) }}</div>
        </div>
        <div class="stat-box">
          <div class="stat-label">已完成文件总占用</div>
          <div class="stat-value tabular-nums">{{ formatBytes(storage.completed_files_bytes) }}</div>
        </div>
        <div class="stat-box">
          <div class="stat-label">临时分片目录占用</div>
          <div class="stat-value tabular-nums">{{ formatBytes(storage.temp_chunks_bytes) }}</div>
        </div>
      </div>

      <h4 style="margin: 8px 0 10px; font-size: 14px;">进行中 / 断电待恢复分片任务</h4>
      <va-data-table :items="activeUploads" :columns="uploadColumns" no-data-html="当前无未完成分片任务">
        <template #cell(progress)="{ rowData }">
          <span class="tabular-nums">
            {{ rowData.uploaded_chunks }} / {{ rowData.total_chunks }} ({{ formatBytes(rowData.size_bytes) }})
          </span>
        </template>
        <template #cell(updated_at)="{ rowData }">
          <span class="tabular-nums">{{ formatTime(rowData.updated_at) }}</span>
        </template>
        <template #cell(actions)="{ rowData }">
          <va-button preset="plain" size="small" color="danger" @click="abortUploadSession(rowData.upload_id)">
            强制清理
          </va-button>
        </template>
      </va-data-table>
    </va-card>

    <!-- User Modal -->
    <va-modal v-model="userModalOpen" hide-default-actions allow-body-scroll size="medium">
      <h3 style="margin: 0 0 12px; font-size: 17px;">{{ editingUser ? `编辑用户：${editingUser.username}` : '新建普通用户' }}</h3>
      <div style="display: flex; flex-direction: column; gap: 14px;">
        <va-input
          v-if="!editingUser"
          v-model="userForm.username"
          label="用户名"
          placeholder="例如: dev_member"
        />
        <va-input
          v-model="userForm.password"
          type="password"
          :label="editingUser ? '重置密码（留空则不修改）' : '初始密码（至少 6 位）'"
        />
        <div>
          <div style="font-size: 13px; font-weight: 600; margin-bottom: 8px;">目录权限矩阵</div>
          <div style="display: flex; flex-direction: column; gap: 8px; max-height: 260px; overflow-y: auto;">
            <div
              v-for="fp in userForm.permissions"
              :key="fp.folder_id"
              style="display: flex; align-items: center; justify-content: space-between; padding: 8px 10px; border: 1px solid var(--trans-border); border-radius: 8px;"
            >
              <div style="display: flex; align-items: center; gap: 6px; min-width: 0;">
                <span style="font-size: 13px; font-weight: 600;">{{ fp.folder_name }}</span>
                <va-chip v-if="isPublicFolder(fp.folder_id)" size="small" color="success" outline>
                  公开 · 默认可下载
                </va-chip>
              </div>
              <div style="display: flex; gap: 14px; flex-shrink: 0;">
                <label
                  :style="{
                    display: 'flex',
                    alignItems: 'center',
                    gap: '4px',
                    fontSize: '12px',
                    cursor: isPublicFolder(fp.folder_id) ? 'not-allowed' : 'pointer',
                    opacity: isPublicFolder(fp.folder_id) ? 0.65 : 1,
                  }"
                  :title="isPublicFolder(fp.folder_id) ? '公开目录默认对所有用户开放下载，不可取消' : ''"
                >
                  <input
                    v-model="fp.can_download"
                    type="checkbox"
                    :disabled="isPublicFolder(fp.folder_id)"
                  /> 下载
                </label>
                <label style="display: flex; align-items: center; gap: 4px; font-size: 12px; cursor: pointer;">
                  <input v-model="fp.can_upload" type="checkbox" @change="fp.can_upload && (fp.can_download = true)" /> 上传
                </label>
                <label style="display: flex; align-items: center; gap: 4px; font-size: 12px; cursor: pointer;">
                  <input v-model="fp.can_delete" type="checkbox" @change="fp.can_delete && (fp.can_download = true)" /> 删除
                </label>
              </div>
            </div>
          </div>
        </div>
        <div style="display: flex; justify-content: flex-end; gap: 8px; margin-top: 6px;">
          <va-button preset="secondary" @click="userModalOpen = false">取消</va-button>
          <va-button color="primary" :loading="savingUser" @click="saveUser">保存</va-button>
        </div>
      </div>
    </va-modal>

    <!-- Folder Modal -->
    <va-modal v-model="folderModalOpen" hide-default-actions allow-body-scroll size="small">
      <h3 style="margin: 0 0 12px; font-size: 17px;">{{ editingFolder ? '编辑目录' : '新建目录' }}</h3>
      <div style="display: flex; flex-direction: column; gap: 14px;">
        <va-input v-model="folderForm.name" label="目录名称" placeholder="例如: 研发镜像库" />
        <va-input v-model="folderForm.description" label="描述说明" placeholder="可选说明" />
        <va-select
          v-model="folderForm.visibility"
          label="可见性级别"
          :options="[
            { text: '公开（未登录访客可查看下载）', value: 'public' },
            { text: '私有（仅超管及授权用户可见）', value: 'private' },
          ]"
          value-by="value"
          text-by="text"
        />
        <div style="display: flex; justify-content: flex-end; gap: 8px; margin-top: 6px;">
          <va-button preset="secondary" @click="folderModalOpen = false">取消</va-button>
          <va-button color="primary" :loading="savingFolder" @click="saveFolder">保存</va-button>
        </div>
      </div>
    </va-modal>

    <!-- Unified Danger Confirmation Modal -->
    <va-modal v-model="confirmModalOpen" hide-default-actions allow-body-scroll size="small">
      <h3 style="margin: 0 0 8px; font-size: 17px;">{{ confirmTitle }}</h3>
      <p style="margin: 0 0 18px; font-size: 13px; color: var(--trans-text-secondary);">
        {{ confirmMessage }}
      </p>
      <div style="display: flex; justify-content: flex-end; gap: 8px;">
        <va-button preset="secondary" @click="confirmModalOpen = false">取消</va-button>
        <va-button color="danger" :loading="confirmLoading" @click="executeAdminConfirm">确认删除</va-button>
      </div>
    </va-modal>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref, watch } from 'vue'
import { Shield, UserPlus, FolderPlus, Trash2 } from 'lucide-vue-next'
import {
  api,
  type ActiveUploadView,
  type DiskUsage,
  type FolderPermInput,
  type FolderView,
  type UserWithPerms,
} from '../api/client'
import { formatBytes, formatTime } from '../utils/format'

const props = defineProps<{
  activeTab: 'admin-users' | 'admin-folders' | 'admin-storage'
  folders: FolderView[]
}>()

const emit = defineEmits<{
  (e: 'update:activeTab', v: 'admin-users' | 'admin-folders' | 'admin-storage'): void
  (e: 'refresh-folders'): void
  (e: 'refresh-storage', usage: DiskUsage): void
  (e: 'notify', msg: string, color?: string): void
}>()

const users = ref<UserWithPerms[]>([])
const loadingUsers = ref(false)
const storage = ref<DiskUsage | null>(null)
const activeUploads = ref<ActiveUploadView[]>([])
const gcLoading = ref(false)

const userModalOpen = ref(false)
const editingUser = ref<UserWithPerms | null>(null)
const savingUser = ref(false)
const userForm = reactive({
  username: '',
  password: '',
  permissions: [] as FolderPermInput[],
})

const folderModalOpen = ref(false)
const editingFolder = ref<FolderView | null>(null)
const savingFolder = ref(false)
const folderForm = reactive({
  name: '',
  description: '',
  visibility: 'private' as 'public' | 'private',
})

const confirmModalOpen = ref(false)
const confirmLoading = ref(false)
const confirmTitle = ref('')
const confirmMessage = ref('')
let pendingConfirmAction: (() => Promise<void>) | null = null

const userColumns = [
  { key: 'username', label: '用户名' },
  { key: 'role', label: '角色' },
  { key: 'is_active', label: '状态' },
  { key: 'permissions', label: '目录授权' },
  { key: 'actions', label: '操作', align: 'right' as const },
]

const folderColumns = [
  { key: 'name', label: '目录名' },
  { key: 'visibility', label: '可见性' },
  { key: 'file_count', label: '文件数' },
  { key: 'total_bytes', label: '占用空间' },
  { key: 'description', label: '描述' },
  { key: 'actions', label: '操作', align: 'right' as const },
]

const uploadColumns = [
  { key: 'original_name', label: '文件名' },
  { key: 'folder_name', label: '目标目录' },
  { key: 'username', label: '上传账号' },
  { key: 'progress', label: '分片进度' },
  { key: 'updated_at', label: '最后活跃' },
  { key: 'actions', label: '操作', align: 'right' as const },
]

async function loadUsers() {
  loadingUsers.value = true
  try {
    users.value = await api.listUsers()
  } catch (err: any) {
    emit('notify', err?.message || '加载用户失败', 'danger')
  } finally {
    loadingUsers.value = false
  }
}

async function loadStorageAndActive() {
  try {
    const [st, up] = await Promise.all([api.adminStorage(), api.listActiveUploads(true)])
    storage.value = st
    activeUploads.value = up
    emit('refresh-storage', st)
  } catch (err: any) {
    emit('notify', err?.message || '加载存储信息失败', 'danger')
  }
}

function isPublicFolder(folderId: number): boolean {
  return props.folders.some((f) => f.id === folderId && f.visibility === 'public')
}

function buildPermMatrix(existing: FolderPermInput[]): FolderPermInput[] {
  const map = new Map(existing.map((p) => [p.folder_id, p]))
  return props.folders.map((f) => {
    const hit = map.get(f.id)
    const isPub = f.visibility === 'public'
    return {
      folder_id: f.id,
      folder_name: f.name,
      can_download: isPub ? true : (hit?.can_download ?? false),
      can_upload: hit?.can_upload ?? false,
      can_delete: hit?.can_delete ?? false,
    }
  })
}

function openCreateUser() {
  editingUser.value = null
  userForm.username = ''
  userForm.password = ''
  userForm.permissions = buildPermMatrix([])
  userModalOpen.value = true
}

function openEditUser(u: UserWithPerms) {
  editingUser.value = u
  userForm.username = u.username
  userForm.password = ''
  userForm.permissions = buildPermMatrix(u.permissions)
  userModalOpen.value = true
}

async function saveUser() {
  savingUser.value = true
  const normalizedPerms = userForm.permissions.map((p) => {
    const isPub = isPublicFolder(p.folder_id)
    return {
      ...p,
      can_download: isPub ? p.can_upload || p.can_delete : p.can_download,
    }
  })
  try {
    if (editingUser.value) {
      await api.updateUser(editingUser.value.id, {
        ...(userForm.password ? { password: userForm.password } : {}),
        permissions: normalizedPerms,
      })
    } else {
      await api.createUser({
        username: userForm.username,
        password: userForm.password,
        is_active: true,
        permissions: normalizedPerms,
      })
    }
    userModalOpen.value = false
    await loadUsers()
  } catch (err: any) {
    emit('notify', err?.message || '保存失败', 'danger')
  } finally {
    savingUser.value = false
  }
}

async function toggleUserActive(u: UserWithPerms) {
  try {
    await api.updateUser(u.id, { is_active: !u.is_active })
    await loadUsers()
  } catch (err: any) {
    emit('notify', err?.message || '操作失败', 'danger')
  }
}

function openConfirmModal(title: string, message: string, action: () => Promise<void>) {
  confirmTitle.value = title
  confirmMessage.value = message
  pendingConfirmAction = action
  confirmModalOpen.value = true
}

async function executeAdminConfirm() {
  if (!pendingConfirmAction || confirmLoading.value) return
  confirmLoading.value = true
  try {
    await pendingConfirmAction()
    confirmModalOpen.value = false
  } catch (err: any) {
    emit('notify', err?.message || '删除失败', 'danger')
  } finally {
    confirmLoading.value = false
  }
}

function removeUser(u: UserWithPerms) {
  openConfirmModal(
    '确认删除用户？',
    `即将永久删除账号「${u.username}」，其会话与未完成的临时分片也将被一并清理且不可恢复。`,
    async () => {
      await api.deleteUser(u.id)
      await loadUsers()
    },
  )
}

function openCreateFolder() {
  editingFolder.value = null
  folderForm.name = ''
  folderForm.description = ''
  folderForm.visibility = 'private'
  folderModalOpen.value = true
}

function openEditFolder(f: FolderView) {
  editingFolder.value = f
  folderForm.name = f.name
  folderForm.description = f.description
  folderForm.visibility = f.visibility
  folderModalOpen.value = true
}

async function saveFolder() {
  savingFolder.value = true
  try {
    if (editingFolder.value) {
      await api.updateFolder(editingFolder.value.id, {
        name: folderForm.name,
        description: folderForm.description,
        visibility: folderForm.visibility,
      })
    } else {
      await api.createFolder({
        name: folderForm.name,
        description: folderForm.description,
        visibility: folderForm.visibility,
      })
    }
    folderModalOpen.value = false
    emit('refresh-folders')
  } catch (err: any) {
    emit('notify', err?.message || '保存目录失败', 'danger')
  } finally {
    savingFolder.value = false
  }
}

function removeFolder(f: FolderView) {
  const force = f.file_count > 0
  const msg = force
    ? `目录「${f.name}」包含 ${f.file_count} 个文件，确认强制删除该目录及其全部物理文件吗？此操作不可恢复。`
    : `确认删除空目录「${f.name}」吗？`
  openConfirmModal('确认删除目录？', msg, async () => {
    await api.deleteFolder(f.id, force)
    emit('refresh-folders')
  })
}

async function runGC(allStale: boolean) {
  gcLoading.value = true
  try {
    const res = await api.adminGC(allStale)
    emit('notify', `已清理 ${res.cleaned_sessions} 个分片任务，释放 ${formatBytes(res.freed_bytes)}`, 'success')
    await loadStorageAndActive()
  } catch (err: any) {
    emit('notify', err?.message || '清理失败', 'danger')
  } finally {
    gcLoading.value = false
  }
}

async function abortUploadSession(uploadId: string) {
  try {
    await api.cancelUpload(uploadId)
    await loadStorageAndActive()
  } catch (err: any) {
    emit('notify', err?.message || '清理失败', 'danger')
  }
}

watch(
  () => props.activeTab,
  (tab) => {
    if (tab === 'admin-users') void loadUsers()
    if (tab === 'admin-storage') void loadStorageAndActive()
  },
)

onMounted(() => {
  if (props.activeTab === 'admin-users') void loadUsers()
  if (props.activeTab === 'admin-storage') void loadStorageAndActive()
})
</script>

<style scoped>
.stat-box {
  padding: 12px 14px;
  border-radius: 8px;
  border: 1px solid var(--trans-border);
  background: var(--trans-bg-canvas);
}
.stat-label {
  font-size: 12px;
  color: var(--trans-text-secondary);
  margin-bottom: 4px;
}
.stat-value {
  font-size: 16px;
  font-weight: 700;
}
</style>
