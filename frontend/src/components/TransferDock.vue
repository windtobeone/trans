<template>
  <div
    v-if="tasks.length > 0"
    class="trans-card"
    style="
      position: fixed;
      right: 20px;
      bottom: 20px;
      width: min(440px, calc(100vw - 32px));
      z-index: 900;
      overflow: hidden;
      box-shadow: 0 10px 28px rgba(41, 40, 36, 0.14) !important;
    "
  >
    <!-- Header -->
    <div
      style="
        display: flex;
        align-items: center;
        justify-content: space-between;
        padding: 10px 14px;
        background: var(--trans-bg-sidebar);
        border-bottom: 1px solid var(--trans-border);
        cursor: pointer;
      "
      @click="collapsed = !collapsed"
    >
      <div style="display: flex; align-items: center; gap: 8px;">
        <UploadCloud :size="17" style="color: var(--trans-primary);" />
        <span style="font-weight: 700; font-size: 13px;">
          传输队列 ({{ activeCount }} 进行中 / {{ tasks.length }} 总计)
        </span>
      </div>
      <div style="display: flex; align-items: center; gap: 6px;">
        <va-button
          v-if="completedCount > 0"
          preset="plain"
          size="small"
          @click.stop="clearCompleted"
        >
          清除已完成
        </va-button>
        <ChevronDown v-if="!collapsed" :size="17" />
        <ChevronUp v-else :size="17" />
      </div>
    </div>

    <!-- Task List -->
    <div v-show="!collapsed" style="max-height: 360px; overflow-y: auto; padding: 10px 12px; display: flex; flex-direction: column; gap: 10px;">
      <div
        v-for="t in tasks"
        :key="t.localId"
        style="
          padding: 10px;
          border: 1px solid var(--trans-border);
          border-radius: 8px;
          background: var(--trans-bg-canvas);
        "
      >
        <div style="display: flex; justify-content: space-between; align-items: flex-start; gap: 8px;">
          <div style="min-width: 0; flex: 1;">
            <div style="font-size: 13px; font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap;" :title="t.fileName">
              {{ t.fileName }}
            </div>
            <div class="tabular-nums" style="font-size: 11px; color: var(--trans-text-secondary); margin-top: 2px;">
              目录: {{ t.folderName }} · {{ formatBytes(t.sizeBytes) }}
              <template v-if="t.totalChunks > 0">
                · 分片 {{ t.uploadedCount }}/{{ t.totalChunks }}
              </template>
            </div>
          </div>

          <va-badge
            :text="statusLabel(t.status)"
            :color="statusColor(t.status)"
          />
        </div>

        <va-progress-bar
          :model-value="progressPct(t)"
          :color="statusColor(t.status)"
          size="small"
          style="margin: 8px 0 6px;"
        />

        <div style="display: flex; justify-content: space-between; align-items: center; gap: 8px; flex-wrap: wrap;">
          <div class="tabular-nums" style="font-size: 11px; color: var(--trans-text-secondary);">
            <template v-if="t.status === 'uploading'">
              {{ progressPct(t) }}% · {{ formatSpeed(t.speedBytesPerSec) }} · 剩余 {{ formatDuration(t.etaSeconds) }}
            </template>
            <template v-else-if="t.status === 'interrupted'">
              已落盘 {{ progressPct(t) }}%，选择原文件即可从断点续传
            </template>
            <template v-else-if="t.status === 'error'">
              <span style="color: var(--trans-danger);">{{ t.errorMessage }}</span>
            </template>
            <template v-else-if="t.resumedFromChunkCount > 0 && t.status === 'completed'">
              已从断点跳过 {{ t.resumedFromChunkCount }} 片并校验完成
            </template>
            <template v-else>
              {{ progressPct(t) }}%
            </template>
          </div>

          <div style="display: flex; align-items: center; gap: 4px;">
            <va-button
              v-if="t.status === 'uploading'"
              preset="secondary"
              size="small"
              @click="pauseTask(t)"
            >
              <Pause :size="13" />
            </va-button>
            <va-button
              v-if="t.status === 'paused' || t.status === 'error'"
              preset="secondary"
              size="small"
              color="primary"
              @click="resumeLocalTask(t)"
            >
              <Play :size="13" />
            </va-button>
            <va-button
              v-if="t.status === 'interrupted'"
              size="small"
              color="warning"
              @click="pickFileToResume(t)"
            >
              选择原文件续传
            </va-button>
            <va-button
              v-if="t.status !== 'completed'"
              preset="plain"
              size="small"
              color="danger"
              title="取消并删除临时分片"
              @click="cancelTask(t)"
            >
              <X :size="14" />
            </va-button>
          </div>
        </div>
      </div>
    </div>

    <input
      ref="resumeInputRef"
      type="file"
      style="display: none;"
      @change="onResumeFilePicked"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { UploadCloud, ChevronDown, ChevronUp, Pause, Play, X } from 'lucide-vue-next'
import { api } from '../api/client'
import { formatBytes, formatDuration, formatSpeed } from '../utils/format'
import HashWorker from '../workers/hash.worker?worker'

export interface UploadTask {
  localId: string
  file: File | null
  uploadId: string | null
  folderId: number
  folderName: string
  fileName: string
  sizeBytes: number
  chunkSize: number
  totalChunks: number
  uploadedCount: number
  status: 'hashing' | 'uploading' | 'paused' | 'interrupted' | 'completed' | 'error'
  speedBytesPerSec: number
  etaSeconds: number
  resumedFromChunkCount: number
  errorMessage: string
  abortCtrl?: AbortController
}

const emit = defineEmits<{
  (e: 'completed'): void
  (e: 'notify', msg: string, color?: string): void
}>()

const tasks = ref<UploadTask[]>([])
const collapsed = ref(false)
const resumeInputRef = ref<HTMLInputElement | null>(null)
const pendingResumeTask = ref<UploadTask | null>(null)

// Single reusable Web Worker for non-blocking SHA-256 hashing.
const worker = new HashWorker()
let workerSeq = 0
const workerPending = new Map<number, { resolve: (hex: string) => void; reject: (err: Error) => void }>()

worker.onmessage = (ev: MessageEvent<{ id: number; sha256?: string; error?: string }>) => {
  const { id, sha256, error } = ev.data
  const p = workerPending.get(id)
  if (!p) return
  workerPending.delete(id)
  if (error || !sha256) {
    p.reject(new Error(error || 'SHA-256 计算失败'))
  } else {
    p.resolve(sha256)
  }
}

onBeforeUnmount(() => {
  for (const t of tasks.value) {
    t.abortCtrl?.abort()
  }
  worker.terminate()
})

function hashBuffer(buffer: ArrayBuffer): Promise<string> {
  const id = ++workerSeq
  return new Promise((resolve, reject) => {
    workerPending.set(id, { resolve, reject })
    worker.postMessage({ id, buffer }, [buffer])
  })
}

async function computeFingerprint(file: File): Promise<string> {
  const sampleSize = Math.min(256 * 1024, file.size)
  const headBuf = await file.slice(0, sampleSize).arrayBuffer()
  const tailStart = Math.max(0, file.size - sampleSize)
  const tailBuf = await file.slice(tailStart, file.size).arrayBuffer()
  const [headHex, tailHex] = await Promise.all([hashBuffer(headBuf), hashBuffer(tailBuf)])
  return `${file.size}-${headHex.slice(0, 16)}-${tailHex.slice(0, 16)}`
}

const activeCount = computed(() => tasks.value.filter((t) => t.status === 'uploading' || t.status === 'hashing').length)
const completedCount = computed(() => tasks.value.filter((t) => t.status === 'completed').length)

function progressPct(t: UploadTask): number {
  if (t.status === 'completed') return 100
  if (!t.totalChunks) return 0
  return Math.min(100, Math.round((t.uploadedCount / t.totalChunks) * 100))
}

function statusLabel(s: UploadTask['status']): string {
  switch (s) {
    case 'hashing':
      return '准备中'
    case 'uploading':
      return '上传中'
    case 'paused':
      return '已暂停'
    case 'interrupted':
      return '待续传'
    case 'completed':
      return '已完成'
    case 'error':
      return '出错'
  }
}

function statusColor(s: UploadTask['status']): string {
  switch (s) {
    case 'completed':
      return 'success'
    case 'paused':
    case 'interrupted':
      return 'warning'
    case 'error':
      return 'danger'
    default:
      return 'primary'
  }
}

async function syncActiveFromServer() {
  try {
    const active = await api.listActiveUploads(false)
    for (const item of active) {
      const exists = tasks.value.some((t) => t.uploadId === item.upload_id)
      if (!exists) {
        tasks.value.push({
          localId: `srv-${item.upload_id}`,
          file: null,
          uploadId: item.upload_id,
          folderId: item.folder_id,
          folderName: item.folder_name,
          fileName: item.original_name,
          sizeBytes: item.size_bytes,
          chunkSize: item.chunk_size,
          totalChunks: item.total_chunks,
          uploadedCount: item.uploaded_chunks,
          status: 'interrupted',
          speedBytesPerSec: 0,
          etaSeconds: 0,
          resumedFromChunkCount: item.uploaded_chunks,
          errorMessage: '',
        })
      }
    }
  } catch {
    // Ignore when unauthenticated
  }
}

function clearAllOnLogout() {
  for (const t of tasks.value) {
    t.abortCtrl?.abort()
  }
  tasks.value = []
}

function enqueueFiles(fileList: FileList | File[], folderId: number, folderName: string) {
  collapsed.value = false
  const files = Array.from(fileList)
  for (const f of files) {
    if (f.size <= 0) {
      emit('notify', `文件 "${f.name}" 为空文件（0 字节），不支持上传`, 'warning')
      continue
    }
    const existingInterrupted = tasks.value.find(
      (t) =>
        t.status === 'interrupted' &&
        t.folderId === folderId &&
        t.fileName === f.name &&
        t.sizeBytes === f.size,
    )
    if (existingInterrupted) {
      existingInterrupted.file = f
      void runUploadTask(existingInterrupted)
      continue
    }

    const task: UploadTask = {
      localId: `loc-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      file: f,
      uploadId: null,
      folderId,
      folderName,
      fileName: f.name,
      sizeBytes: f.size,
      chunkSize: 8 * 1024 * 1024,
      totalChunks: 0,
      uploadedCount: 0,
      status: 'hashing',
      speedBytesPerSec: 0,
      etaSeconds: 0,
      resumedFromChunkCount: 0,
      errorMessage: '',
    }
    tasks.value.unshift(task)
    void runUploadTask(task)
  }
}

function pickFileToResume(task: UploadTask) {
  pendingResumeTask.value = task
  resumeInputRef.value?.click()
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
  target.file = picked
  void runUploadTask(target)
}

function pauseTask(task: UploadTask) {
  task.status = 'paused'
  task.abortCtrl?.abort()
}

function resumeLocalTask(task: UploadTask) {
  if (!task.file) {
    pickFileToResume(task)
    return
  }
  void runUploadTask(task)
}

async function cancelTask(task: UploadTask) {
  task.abortCtrl?.abort()
  if (task.uploadId) {
    try {
      await api.cancelUpload(task.uploadId)
    } catch {
      // Ignore already gone
    }
  }
  tasks.value = tasks.value.filter((t) => t.localId !== task.localId)
}

function clearCompleted() {
  tasks.value = tasks.value.filter((t) => t.status !== 'completed')
}

async function runUploadTask(task: UploadTask) {
  if (!task.file) return
  const file = task.file
  task.status = 'hashing'
  task.errorMessage = ''
  task.abortCtrl = new AbortController()

  try {
    const fingerprint = await computeFingerprint(file)
    const init = await api.initUpload({
      folder_id: task.folderId,
      original_name: file.name,
      size_bytes: file.size,
      file_fingerprint: fingerprint,
    })

    task.uploadId = init.upload_id
    task.chunkSize = init.chunk_size
    task.totalChunks = init.total_chunks
    const uploadedSet = new Set<number>(init.uploaded_chunks || [])
    task.uploadedCount = uploadedSet.size
    task.resumedFromChunkCount = init.resumed ? uploadedSet.size : 0
    if (init.resumed && uploadedSet.size > 0) {
      emit('notify', `检测到 "${file.name}" 已落盘 ${uploadedSet.size}/${init.total_chunks} 分片，已自动断点续传`, 'info')
    }

    const pendingIndices: number[] = []
    for (let i = 0; i < init.total_chunks; i++) {
      if (!uploadedSet.has(i)) {
        pendingIndices.push(i)
      }
    }

    task.status = 'uploading'
    let bytesTransferredInRun = 0
    const startMs = performance.now()
    let cursor = 0
    const concurrency = 3

    const workerLoop = async () => {
      while (cursor < pendingIndices.length) {
        if (task.status !== 'uploading' || task.abortCtrl?.signal.aborted) {
          return
        }
        const idx = pendingIndices[cursor++]
        const start = idx * task.chunkSize
        const end = Math.min(start + task.chunkSize, file.size)
        const blob = file.slice(start, end)
        const buf = await blob.arrayBuffer()
        const sha256 = await hashBuffer(buf)

        await api.uploadChunk(init.upload_id, idx, blob, sha256, task.abortCtrl?.signal)
        task.uploadedCount++
        bytesTransferredInRun += end - start

        const elapsedSec = Math.max(0.2, (performance.now() - startMs) / 1000)
        const speed = bytesTransferredInRun / elapsedSec
        task.speedBytesPerSec = speed
        const remainingBytes = Math.max(0, (task.totalChunks - task.uploadedCount) * task.chunkSize)
        task.etaSeconds = speed > 0 ? remainingBytes / speed : 0
      }
    }

    await Promise.all(Array.from({ length: Math.min(concurrency, Math.max(1, pendingIndices.length)) }, workerLoop))

    if (task.status !== 'uploading') return

    await api.completeUpload(init.upload_id)
    task.status = 'completed'
    task.speedBytesPerSec = 0
    task.etaSeconds = 0
    emit('notify', `"${file.name}" 上传并校验完成`, 'success')
    emit('completed')
  } catch (err: any) {
    if (err?.name === 'AbortError' || (task.status as UploadTask['status']) === 'paused') {
      return
    }
    task.status = 'error'
    task.errorMessage = err?.message || '上传失败'
    emit('notify', `"${file.name}" 上传失败: ${task.errorMessage}`, 'danger')
  }
}

defineExpose({
  enqueueFiles,
  syncActiveFromServer,
  clearAllOnLogout,
})
</script>
