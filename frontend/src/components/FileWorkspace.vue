<template>
  <div
    style="position: relative; min-height: calc(100vh - 88px); display: flex; flex-direction: column; gap: 16px;"
    @dragenter.prevent="onDragEnter"
    @dragover.prevent="onDragOver"
    @dragleave.prevent="onDragLeave"
    @drop.prevent="onDrop"
  >
    <!-- Full-workspace Drag & Drop Overlay -->
    <div
      v-if="dragActive"
      style="
        position: fixed;
        inset: 56px 0 0 0;
        z-index: 800;
        background: rgba(243, 241, 236, 0.88);
        backdrop-filter: blur(4px);
        display: flex;
        align-items: center;
        justify-content: center;
        pointer-events: none;
      "
    >
      <div
        style="
          border: 2px dashed var(--trans-primary);
          border-radius: 14px;
          padding: 40px 56px;
          background: var(--trans-bg-surface);
          text-align: center;
          max-width: 480px;
        "
      >
        <UploadCloud :size="44" style="color: var(--trans-primary); margin-bottom: 12px;" />
        <div style="font-size: 18px; font-weight: 700; margin-bottom: 6px;">
          {{ canUploadTarget ? `松开以上传至「${uploadTargetFolder?.name}」` : '当前目录没有上传权限' }}
        </div>
        <div style="font-size: 13px; color: var(--trans-text-secondary);">
          {{ canUploadTarget ? '支持最大 20 GB 单文件分片校验与断电续传' : '请先登录或切换至有上传权限的目录' }}
        </div>
      </div>
    </div>

    <!-- Header & Filter Card -->
    <va-card class="trans-card" style="padding: 16px 18px;">
      <div style="display: flex; justify-content: space-between; align-items: center; gap: 12px; flex-wrap: wrap; margin-bottom: 14px;">
        <div>
          <div style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap;">
            <h2 style="margin: 0; font-size: 18px; font-weight: 700;">
              {{ currentFolder ? currentFolder.name : '全部可见文件' }}
            </h2>
            <va-chip
              v-if="currentFolder"
              size="small"
              :color="currentFolder.visibility === 'public' ? 'success' : 'warning'"
              outline
            >
              {{ currentFolder.visibility === 'public' ? '公开 · 访客可下载' : '私有 · 授权可见' }}
            </va-chip>
            <va-chip v-if="currentFolder?.permissions.can_upload" size="small" color="primary" outline>
              可上传
            </va-chip>
            <va-chip v-if="currentFolder?.permissions.can_delete" size="small" color="danger" outline>
              可删除
            </va-chip>
          </div>
          <p v-if="currentFolder?.description" style="margin: 4px 0 0; font-size: 13px; color: var(--trans-text-secondary);">
            {{ currentFolder.description }}
          </p>
        </div>

        <!-- Primary Upload & Batch Actions -->
        <div style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap;">
          <va-button-group v-if="selectedFiles.length > 0" preset="secondary">
            <va-button color="primary" size="small" @click="batchDownload">
              <Download :size="14" style="margin-right: 5px;" /> 打包下载 ({{ selectedFiles.length }})
            </va-button>
            <va-button
              v-if="canBatchDelete"
              color="danger"
              size="small"
              @click="confirmBatchDelete"
            >
              <Trash2 :size="14" style="margin-right: 5px;" /> 批量删除
            </va-button>
          </va-button-group>

          <template v-if="uploadableFolders.length > 0">
            <va-button
              v-if="currentFolder && currentFolder.permissions.can_upload"
              color="primary"
              @click="triggerFilePicker(currentFolder.id)"
            >
              <Upload :size="15" style="margin-right: 6px;" /> 上传文件
            </va-button>
            <va-dropdown v-else placement="bottom-end">
              <template #anchor>
                <va-button color="primary">
                  <Upload :size="15" style="margin-right: 6px;" /> 上传到目录
                </va-button>
              </template>
              <va-dropdown-content style="padding: 6px; min-width: 180px;">
                <div style="font-size: 11px; color: var(--trans-text-secondary); padding: 4px 8px;">选择目标上传目录</div>
                <va-button
                  v-for="uf in uploadableFolders"
                  :key="uf.id"
                  preset="plain"
                  size="small"
                  style="width: 100%; justify-content: flex-start;"
                  @click="triggerFilePicker(uf.id)"
                >
                  {{ uf.name }}
                </va-button>
              </va-dropdown-content>
            </va-dropdown>
          </template>
        </div>
      </div>

      <!-- Search + ButtonToggle Time Filter + Sort -->
      <div style="display: flex; align-items: center; gap: 12px; flex-wrap: wrap;">
        <va-input
          v-model="searchQuery"
          placeholder="模糊搜索文件名..."
          clearable
          style="flex: 1; min-width: 220px;"
        >
          <template #prependInner>
            <Search :size="15" style="color: var(--trans-text-secondary);" />
          </template>
        </va-input>

        <va-button-toggle
          v-model="timePreset"
          :options="timePresetOptions"
          color="primary"
          preset="secondary"
          size="small"
          border-color="primary"
        />

        <div style="display: flex; align-items: center; gap: 6px;">
          <va-select
            v-model="sortBy"
            :options="sortOptions"
            value-by="value"
            text-by="text"
            style="width: 128px;"
          />
          <va-button
            preset="secondary"
            size="small"
            :title="sortOrder === 'desc' ? '当前降序，点击切换升序' : '当前升序，点击切换降序'"
            @click="sortOrder = sortOrder === 'desc' ? 'asc' : 'desc'"
          >
            <ArrowDownWideNarrow v-if="sortOrder === 'desc'" :size="16" />
            <ArrowUpNarrowWide v-else :size="16" />
          </va-button>
        </div>
      </div>

      <!-- Custom Time Range Row -->
      <div
        v-if="timePreset === 'custom'"
        style="display: flex; align-items: center; gap: 10px; flex-wrap: wrap; margin-top: 10px; padding-top: 10px; border-top: 1px dashed var(--trans-border);"
      >
        <span style="font-size: 12px; color: var(--trans-text-secondary);">自定义上传时间范围：</span>
        <input v-model="customStart" type="datetime-local" class="trans-date-input" />
        <span style="color: var(--trans-text-secondary);">至</span>
        <input v-model="customEnd" type="datetime-local" class="trans-date-input" />
        <va-button preset="secondary" size="small" @click="loadFiles(1)">应用筛选</va-button>
      </div>
    </va-card>

    <!-- File List Card -->
    <va-card class="trans-card" style="padding: 10px 16px 16px; flex: 1;">
      <va-data-table
        v-model="tableSelection"
        :items="tableItems"
        :columns="columns"
        :loading="loading"
        :row-bind="rowBind"
        selectable
        select-mode="multiple"
        items-track-by="id"
        no-data-html="<div style='padding:36px;color:var(--trans-text-secondary);'>暂无符合条件的文件</div>"
      >
        <template #cell(original_name)="{ rowData }">
          <div style="display: flex; align-items: center; gap: 8px; max-width: 360px;">
            <UploadCloud
              v-if="rowData.row_kind === 'upload'"
              :size="16"
              style="color: var(--trans-primary); flex-shrink: 0;"
            />
            <FileArchive v-else-if="isArchive(rowData.original_name)" :size="16" style="color: var(--trans-warning); flex-shrink: 0;" />
            <FileText v-else :size="16" style="color: var(--trans-primary); flex-shrink: 0;" />
            <span
              style="font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;"
              :title="rowData.original_name"
            >
              {{ rowData.original_name }}
            </span>
          </div>
        </template>

        <template #cell(folder_name)="{ rowData }">
          <va-chip size="small" :color="rowData.folder_visibility === 'public' ? 'success' : 'warning'" outline>
            {{ rowData.folder_name }}
          </va-chip>
        </template>

        <template #cell(size_bytes)="{ rowData }">
          <span v-if="rowData.row_kind === 'upload'" class="tabular-nums" style="white-space: nowrap;">
            {{ formatBytes(rowData.uploaded_bytes) }} / {{ formatBytes(rowData.size_bytes) }}
          </span>
          <span v-else class="tabular-nums">{{ formatBytes(rowData.size_bytes) }}</span>
        </template>

        <template #cell(integrity_status)="{ rowData }">
          <div v-if="rowData.row_kind === 'upload'" style="min-width: 195px; max-width: 260px;">
            <div
              class="tabular-nums"
              style="display: flex; align-items: center; justify-content: space-between; gap: 10px; font-size: 12px; margin-bottom: 4px;"
            >
              <template v-if="rowData.task.status === 'uploading'">
                <span style="color: var(--trans-primary); font-weight: 600;">
                  {{ formatSpeed(rowData.task.speedBytesPerSec) }}
                </span>
                <span style="color: var(--trans-text-secondary);">
                  剩余 {{ formatDuration(rowData.task.etaSeconds) }}
                </span>
              </template>
              <template v-else-if="rowData.task.status === 'hashing'">
                <span style="color: var(--trans-primary); font-weight: 600;">校验指纹中...</span>
                <span style="color: var(--trans-text-secondary);">准备中</span>
              </template>
              <template v-else-if="rowData.task.status === 'completing'">
                <span style="color: var(--trans-primary); font-weight: 600;">校验落盘中...</span>
                <span style="color: var(--trans-text-secondary);">100%</span>
              </template>
              <template v-else-if="rowData.task.status === 'paused'">
                <span style="color: var(--trans-warning); font-weight: 600;">已暂停</span>
                <span style="color: var(--trans-text-secondary);">{{ uploadPct(rowData.task) }}%</span>
              </template>
              <template v-else-if="rowData.task.status === 'interrupted'">
                <span style="color: var(--trans-warning); font-weight: 600;">待续传</span>
                <span style="color: var(--trans-text-secondary);">已落盘 {{ uploadPct(rowData.task) }}%</span>
              </template>
              <template v-else-if="rowData.task.status === 'error'">
                <span
                  style="color: var(--trans-danger); font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;"
                  :title="rowData.task.errorMessage"
                >
                  {{ rowData.task.errorMessage }}
                </span>
              </template>
            </div>
            <va-progress-bar
              :model-value="uploadPct(rowData.task)"
              :color="uploadStatusColor(rowData.task.status)"
              size="small"
            />
          </div>
          <va-chip
            v-else
            size="small"
            color="success"
            outline
            :title="`SHA-256: ${rowData.sha256}`"
          >
            {{ rowData.integrity_status === 'verified_full' ? '完整校验' : '分片校验' }}
          </va-chip>
        </template>

        <template #cell(created_at)="{ rowData }">
          <span v-if="rowData.row_kind === 'upload'" class="tabular-nums" style="color: var(--trans-text-secondary); font-size: 12px; white-space: nowrap;">
            <template v-if="rowData.task.totalChunks > 0">
              分片 {{ rowData.task.uploadedCount }}/{{ rowData.task.totalChunks }} · {{ uploadPct(rowData.task) }}%
            </template>
            <template v-else>
              准备分片...
            </template>
          </span>
          <span v-else class="tabular-nums" style="color: var(--trans-text-secondary); font-size: 13px;">
            {{ formatTime(rowData.created_at) }}
          </span>
        </template>

        <template #cell(actions)="{ rowData }">
          <div v-if="rowData.row_kind === 'upload'" style="display: flex; align-items: center; gap: 6px; justify-content: flex-end;">
            <va-button
              v-if="rowData.task.status === 'uploading'"
              preset="secondary"
              size="small"
              title="暂停上传"
              @click="pauseTask(rowData.task)"
            >
              <Pause :size="14" />
            </va-button>
            <va-button
              v-if="rowData.task.status === 'paused' || rowData.task.status === 'error'"
              preset="secondary"
              size="small"
              color="primary"
              title="继续上传"
              @click="resumeLocalOrPick(rowData.task)"
            >
              <Play :size="14" />
            </va-button>
            <va-button
              v-if="rowData.task.status === 'interrupted'"
              size="small"
              color="warning"
              @click="pickFileToResume(rowData.task)"
            >
              选择原文件续传
            </va-button>
            <va-button
              v-if="rowData.task.status !== 'completing'"
              preset="plain"
              size="small"
              color="danger"
              title="取消并清理临时分片"
              @click="cancelTask(rowData.task)"
            >
              <X :size="15" />
            </va-button>
          </div>
          <div v-else style="display: flex; align-items: center; gap: 6px; justify-content: flex-end;">
            <a
              v-if="rowData.can_download"
              :href="api.downloadUrl(rowData.id)"
              style="text-decoration: none;"
            >
              <va-button preset="secondary" size="small" color="primary" title="下载文件（支持断点续传）">
                <Download :size="14" style="margin-right: 4px;" /> 下载
              </va-button>
            </a>
            <va-button
              v-if="rowData.can_delete"
              preset="plain"
              size="small"
              color="danger"
              title="删除文件"
              @click="confirmSingleDelete(rowData)"
            >
              <Trash2 :size="15" />
            </va-button>
          </div>
        </template>
      </va-data-table>

      <!-- Pagination -->
      <div
        v-if="total > 0"
        style="display: flex; justify-content: space-between; align-items: center; margin-top: 14px; flex-wrap: wrap; gap: 10px;"
      >
        <div class="tabular-nums" style="font-size: 13px; color: var(--trans-text-secondary);">
          共 {{ total }} 个文件 · 第 {{ page }} / {{ totalPages }} 页
        </div>
        <div style="display: flex; align-items: center; gap: 10px;">
          <va-select
            v-model="pageSize"
            :options="[20, 50, 100]"
            style="width: 84px;"
          />
          <va-pagination
            v-model="page"
            :pages="totalPages"
            :visible-pages="5"
            buttons-preset="secondary"
            color="primary"
          />
        </div>
      </div>
    </va-card>

    <input
      ref="fileInputRef"
      type="file"
      multiple
      style="display: none;"
      @change="onFilesSelected"
    />

    <input
      ref="resumeInputRef"
      type="file"
      style="display: none;"
      @change="onResumeFilePicked"
    />

    <!-- Delete confirmation modal -->
    <va-modal v-model="deleteModalOpen" hide-default-actions size="small">
      <h3 style="margin: 0 0 8px; font-size: 17px;">确认删除文件？</h3>
      <p style="margin: 0 0 18px; font-size: 13px; color: var(--trans-text-secondary);">
        {{ deleteTargetLabel }} 删除后物理文件将被立即清理且不可恢复。
      </p>
      <div style="display: flex; justify-content: flex-end; gap: 8px;">
        <va-button preset="secondary" @click="deleteModalOpen = false">取消</va-button>
        <va-button color="danger" :loading="deleting" @click="executeDelete">确认删除</va-button>
      </div>
    </va-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import {
  UploadCloud,
  Upload,
  Download,
  Trash2,
  Search,
  ArrowDownWideNarrow,
  ArrowUpNarrowWide,
  FileText,
  FileArchive,
  Pause,
  Play,
  X,
} from 'lucide-vue-next'
import { api, type FileView, type FolderView } from '../api/client'
import { useUploadManager, type UploadTask, type UploadTaskStatus } from '../composables/useUploadManager'
import { formatBytes, formatDuration, formatSpeed, formatTime } from '../utils/format'

const props = defineProps<{
  folders: FolderView[]
  selectedFolderId: number | null
}>()

const emit = defineEmits<{
  (e: 'upload-files', files: FileList, folderId: number, folderName: string): void
  (e: 'refresh-folders'): void
  (e: 'notify', msg: string, color?: string): void
}>()

const files = ref<FileView[]>([])
const total = ref(0)
const page = ref(1)
const pageSize = ref(20)
const loading = ref(false)
const searchQuery = ref('')
const timePreset = ref<'all' | 'today' | '7d' | '30d' | 'custom'>('all')
const customStart = ref('')
const customEnd = ref('')
const sortBy = ref<'created_at' | 'size_bytes' | 'original_name'>('created_at')
const sortOrder = ref<'desc' | 'asc'>('desc')

const selectedFiles = ref<FileView[]>([])
const fileInputRef = ref<HTMLInputElement | null>(null)
const pendingTargetFolderId = ref<number | null>(null)
const resumeInputRef = ref<HTMLInputElement | null>(null)
const pendingResumeTask = ref<UploadTask | null>(null)

const {
  tasks: uploadTasks,
  hasLocalFile,
  pauseTask,
  resumeTask,
  cancelTask,
} = useUploadManager()

type FormalRow = FileView & { row_kind: 'file' }
type UploadRow = {
  id: string
  row_kind: 'upload'
  folder_id: number
  folder_name: string
  folder_visibility: 'public' | 'private'
  original_name: string
  size_bytes: number
  uploaded_bytes: number
  uploaded_by_name: string
  created_at: number
  task: UploadTask
}
type WorkspaceRow = FormalRow | UploadRow

const formalRows = computed<FormalRow[]>(() =>
  files.value.map((f) => ({ ...f, row_kind: 'file' as const })),
)

const visibleUploadRows = computed<UploadRow[]>(() => {
  const q = searchQuery.value.trim().toLowerCase()
  return uploadTasks.value
    .filter((t) => {
      if (props.selectedFolderId !== null && t.folderId !== props.selectedFolderId) return false
      if (q && !t.fileName.toLowerCase().includes(q)) return false
      return true
    })
    .map((t) => {
      const folder = props.folders.find((f) => f.id === t.folderId)
      return {
        id: t.localId,
        row_kind: 'upload' as const,
        folder_id: t.folderId,
        folder_name: t.folderName || folder?.name || '',
        folder_visibility: folder?.visibility || 'public',
        original_name: t.fileName,
        size_bytes: t.sizeBytes,
        uploaded_bytes: t.uploadedBytes,
        uploaded_by_name: t.username || '当前用户',
        created_at: 0,
        task: t,
      }
    })
})

const tableItems = computed<WorkspaceRow[]>(() => [...visibleUploadRows.value, ...formalRows.value])

const tableSelection = computed<WorkspaceRow[]>({
  get: () => {
    const selectedIds = new Set(selectedFiles.value.map((f) => f.id))
    return formalRows.value.filter((r) => selectedIds.has(r.id))
  },
  set: (rows: WorkspaceRow[]) => {
    selectedFiles.value = rows
      .filter((r): r is FormalRow => r.row_kind === 'file')
      .map(({ row_kind: _rk, ...file }) => file)
  },
})

function rowBind(item: Record<string, any>): Record<string, string> {
  return item.row_kind === 'upload' ? { class: 'trans-upload-row' } : {}
}

function uploadPct(t: UploadTask): number {
  if (t.status === 'completing') return 100
  if (t.sizeBytes > 0 && t.uploadedBytes > 0) {
    return Math.min(100, Math.round((t.uploadedBytes / t.sizeBytes) * 100))
  }
  if (!t.totalChunks) return 0
  return Math.min(100, Math.round((t.uploadedCount / t.totalChunks) * 100))
}

function uploadStatusColor(s: UploadTaskStatus): string {
  switch (s) {
    case 'paused':
    case 'interrupted':
      return 'warning'
    case 'error':
      return 'danger'
    default:
      return 'primary'
  }
}

function pickFileToResume(task: UploadTask) {
  pendingResumeTask.value = task
  resumeInputRef.value?.click()
}

function resumeLocalOrPick(task: UploadTask) {
  if (hasLocalFile(task.localId)) {
    resumeTask(task)
  } else {
    pickFileToResume(task)
  }
}

function onResumeFilePicked(ev: Event) {
  const input = ev.target as HTMLInputElement
  const picked = input.files?.[0]
  const target = pendingResumeTask.value
  input.value = ''
  pendingResumeTask.value = null
  if (!picked || !target) return

  if (picked.size !== target.sizeBytes) {
    emit('notify', '所选文件大小与断点任务不匹配，请重新选择原文件', 'danger')
    return
  }
  resumeTask(target, picked)
}

const dragCounter = ref(0)
const dragActive = computed(() => dragCounter.value > 0)

const deleteModalOpen = ref(false)
const deleting = ref(false)
const deleteIds = ref<string[]>([])
const deleteTargetLabel = ref('')

const timePresetOptions = [
  { label: '全部', value: 'all' },
  { label: '今天', value: 'today' },
  { label: '近7天', value: '7d' },
  { label: '近30天', value: '30d' },
  { label: '自定义', value: 'custom' },
]

const sortOptions = [
  { text: '按时间', value: 'created_at' },
  { text: '按大小', value: 'size_bytes' },
  { text: '按文件名', value: 'original_name' },
]

const columns = computed(() => {
  const base = [
    { key: 'original_name', label: '文件名' },
    ...(props.selectedFolderId === null ? [{ key: 'folder_name', label: '所属目录' }] : []),
    { key: 'size_bytes', label: '大小' },
    { key: 'uploaded_by_name', label: '上传者' },
    { key: 'integrity_status', label: '状态 / 校验' },
    { key: 'created_at', label: '上传时间' },
    { key: 'actions', label: '操作', align: 'right' as const },
  ]
  return base
})

const currentFolder = computed(() =>
  props.selectedFolderId == null ? null : props.folders.find((f) => f.id === props.selectedFolderId) || null,
)

const uploadableFolders = computed(() => props.folders.filter((f) => f.permissions.can_upload))

const uploadTargetFolder = computed(() => {
  if (currentFolder.value?.permissions.can_upload) return currentFolder.value
  if (props.selectedFolderId === null && uploadableFolders.value.length === 1) return uploadableFolders.value[0]
  return null
})

const canUploadTarget = computed(() => uploadTargetFolder.value !== null)

const canBatchDelete = computed(() =>
  selectedFiles.value.length > 0 && selectedFiles.value.every((f) => f.can_delete),
)

const totalPages = computed(() => Math.max(1, Math.ceil(total.value / pageSize.value)))

function computeTimeBounds(): { start_time: number | null; end_time: number | null } {
  const nowSec = Math.floor(Date.now() / 1000)
  if (timePreset.value === 'today') {
    const d = new Date()
    d.setHours(0, 0, 0, 0)
    return { start_time: Math.floor(d.getTime() / 1000), end_time: null }
  }
  if (timePreset.value === '7d') {
    return { start_time: nowSec - 7 * 86400, end_time: null }
  }
  if (timePreset.value === '30d') {
    return { start_time: nowSec - 30 * 86400, end_time: null }
  }
  if (timePreset.value === 'custom') {
    const s = customStart.value ? Math.floor(new Date(customStart.value).getTime() / 1000) : null
    const e = customEnd.value ? Math.floor(new Date(customEnd.value).getTime() / 1000) : null
    return { start_time: s, end_time: e }
  }
  return { start_time: null, end_time: null }
}

async function loadFiles(targetPage = page.value) {
  loading.value = true
  page.value = targetPage
  try {
    const bounds = computeTimeBounds()
    const res = await api.listFiles({
      folder_id: props.selectedFolderId,
      q: searchQuery.value,
      start_time: bounds.start_time,
      end_time: bounds.end_time,
      sort_by: sortBy.value,
      order: sortOrder.value,
      page: page.value,
      page_size: pageSize.value,
    })
    files.value = res.items
    total.value = res.total
    selectedFiles.value = []
  } catch (err: any) {
    emit('notify', err?.message || '加载文件列表失败', 'danger')
  } finally {
    loading.value = false
  }
}

let searchTimer: number | undefined
watch(searchQuery, () => {
  window.clearTimeout(searchTimer)
  searchTimer = window.setTimeout(() => void loadFiles(1), 280)
})

watch([() => props.selectedFolderId, timePreset, sortBy, sortOrder, pageSize], () => {
  if (timePreset.value !== 'custom') {
    void loadFiles(1)
  }
})

watch(page, (newPage, oldPage) => {
  if (newPage !== oldPage) {
    void loadFiles(newPage)
  }
})

function triggerFilePicker(folderId: number) {
  pendingTargetFolderId.value = folderId
  fileInputRef.value?.click()
}

function onFilesSelected(ev: Event) {
  const input = ev.target as HTMLInputElement
  const fl = input.files
  const fid = pendingTargetFolderId.value
  if (fl && fl.length > 0 && fid != null) {
    const folder = props.folders.find((f) => f.id === fid)
    emit('upload-files', fl, fid, folder?.name || '')
  }
  input.value = ''
}

function onDragEnter(ev: DragEvent) {
  if (!ev.dataTransfer?.types?.includes('Files')) return
  dragCounter.value++
}
function onDragOver(ev: DragEvent) {
  if (ev.dataTransfer) {
    ev.dataTransfer.dropEffect = canUploadTarget.value ? 'copy' : 'none'
  }
}
function onDragLeave() {
  dragCounter.value = Math.max(0, dragCounter.value - 1)
}
function onDrop(ev: DragEvent) {
  dragCounter.value = 0
  const fl = ev.dataTransfer?.files
  if (!fl || fl.length === 0) return
  const target = uploadTargetFolder.value
  if (!target) {
    emit('notify', '请先进入拥有上传权限的目录再拖入文件', 'warning')
    return
  }
  emit('upload-files', fl, target.id, target.name)
}

function batchDownload() {
  if (selectedFiles.value.length === 0) return
  api.triggerBatchDownload(selectedFiles.value.map((f) => f.id))
}

function confirmSingleDelete(f: FileView) {
  deleteIds.value = [f.id]
  deleteTargetLabel.value = `即将删除「${f.original_name}」。`
  deleteModalOpen.value = true
}

function confirmBatchDelete() {
  deleteIds.value = selectedFiles.value.map((f) => f.id)
  deleteTargetLabel.value = `即将批量删除已选的 ${deleteIds.value.length} 个文件。`
  deleteModalOpen.value = true
}

async function executeDelete() {
  deleting.value = true
  try {
    if (deleteIds.value.length === 1) {
      await api.deleteFile(deleteIds.value[0])
    } else {
      await api.batchDeleteFiles(deleteIds.value)
    }
    deleteModalOpen.value = false
    emit('notify', '文件已删除', 'success')
    emit('refresh-folders')
    await loadFiles(page.value)
  } catch (err: any) {
    emit('notify', err?.message || '删除失败', 'danger')
  } finally {
    deleting.value = false
  }
}

function isArchive(name: string): boolean {
  return /\.(zip|tar|gz|tgz|7z|rar|iso|img)$/i.test(name)
}

onMounted(() => {
  void loadFiles(1)
})

defineExpose({ loadFiles })
</script>

<style scoped>
.trans-date-input {
  padding: 5px 10px;
  border-radius: 6px;
  border: 1px solid var(--trans-border);
  background: var(--trans-bg-canvas);
  color: var(--trans-text-primary);
  font-size: 13px;
}

:deep(.trans-upload-row) {
  background-color: rgba(44, 98, 214, 0.04);
}

:deep(.trans-upload-row td:first-child .va-checkbox) {
  visibility: hidden;
  pointer-events: none;
}
</style>
