import { computed, reactive, ref } from 'vue'
import { api } from '../api/client'
import HashWorker from '../workers/hash.worker?worker'

export type UploadTaskStatus =
  | 'hashing'
  | 'uploading'
  | 'completing'
  | 'paused'
  | 'interrupted'
  | 'error'

export interface UploadTask {
  localId: string
  uploadId: string | null
  folderId: number
  folderName: string
  username: string
  fileName: string
  sizeBytes: number
  chunkSize: number
  totalChunks: number
  uploadedCount: number
  uploadedBytes: number
  status: UploadTaskStatus
  speedBytesPerSec: number
  etaSeconds: number
  resumedFromChunkCount: number
  errorMessage: string
}

const tasks = ref<UploadTask[]>([])
const fileMap = new Map<string, File>()
const abortMap = new Map<string, AbortController>()

let worker: Worker | null = null
let workerSeq = 0
const workerPending = new Map<number, { resolve: (hex: string) => void; reject: (err: Error) => void }>()

let onCompletedHandler: ((task: UploadTask) => Promise<void> | void) | null = null
let onNotifyHandler: ((message: string, color?: string) => void) | null = null

function ensureWorker(): Worker {
  if (worker) return worker
  worker = new HashWorker()
  worker.onmessage = (ev: MessageEvent<{ id: number; sha256?: string; error?: string }>) => {
    const { id, sha256, error } = ev.data
    const pending = workerPending.get(id)
    if (!pending) return
    workerPending.delete(id)
    if (error || !sha256) {
      pending.reject(new Error(error || 'SHA-256 计算失败'))
    } else {
      pending.resolve(sha256)
    }
  }
  worker.onerror = (ev) => {
    const err = new Error(ev.message || '哈希计算线程异常')
    for (const [, pending] of workerPending) {
      pending.reject(err)
    }
    workerPending.clear()
  }
  return worker
}

function hashBuffer(buffer: ArrayBuffer): Promise<string> {
  const id = ++workerSeq
  const w = ensureWorker()
  return new Promise((resolve, reject) => {
    workerPending.set(id, { resolve, reject })
    w.postMessage({ id, buffer }, [buffer])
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

function chunkByteLength(totalSize: number, chunkSize: number, index: number): number {
  const start = index * chunkSize
  return Math.max(0, Math.min(chunkSize, totalSize - start))
}

async function runUploadTask(task: UploadTask) {
  const file = fileMap.get(task.localId)
  if (!file) return

  task.status = 'hashing'
  task.errorMessage = ''
  task.speedBytesPerSec = 0
  task.etaSeconds = 0

  const abortCtrl = new AbortController()
  abortMap.set(task.localId, abortCtrl)

  try {
    const fingerprint = await computeFingerprint(file)
    if (abortCtrl.signal.aborted) return

    const init = await api.initUpload({
      folder_id: task.folderId,
      original_name: file.name,
      size_bytes: file.size,
      file_fingerprint: fingerprint,
    })
    if (abortCtrl.signal.aborted) return

    task.uploadId = init.upload_id
    task.chunkSize = init.chunk_size
    task.totalChunks = init.total_chunks
    const uploadedSet = new Set<number>(init.uploaded_chunks || [])
    task.uploadedCount = uploadedSet.size
    task.resumedFromChunkCount = init.resumed ? uploadedSet.size : 0

    let baseBytes = 0
    for (const idx of uploadedSet) {
      baseBytes += chunkByteLength(file.size, init.chunk_size, idx)
    }
    task.uploadedBytes = Math.min(file.size, baseBytes)

    if (init.resumed && uploadedSet.size > 0) {
      onNotifyHandler?.(
        `检测到 "${file.name}" 已落盘 ${uploadedSet.size}/${init.total_chunks} 分片，已自动断点续传`,
        'info',
      )
    }

    const pendingIndices: number[] = []
    for (let i = 0; i < init.total_chunks; i++) {
      if (!uploadedSet.has(i)) {
        pendingIndices.push(i)
      }
    }

    task.status = 'uploading'
    let completedNewBytes = 0
    const inFlightBytes = new Map<number, number>()
    const startMs = performance.now()
    let cursor = 0
    const concurrency = 3

    const recomputeProgress = () => {
      let activeSum = 0
      for (const loaded of inFlightBytes.values()) {
        activeSum += loaded
      }
      const totalDone = Math.min(file.size, baseBytes + completedNewBytes + activeSum)
      task.uploadedBytes = totalDone

      const transferredInRun = completedNewBytes + activeSum
      const elapsedSec = Math.max(0.2, (performance.now() - startMs) / 1000)
      const speed = transferredInRun / elapsedSec
      task.speedBytesPerSec = speed
      const remainingBytes = Math.max(0, file.size - totalDone)
      task.etaSeconds = speed > 0 ? remainingBytes / speed : 0
    }

    const workerLoop = async () => {
      while (cursor < pendingIndices.length) {
        if (task.status !== 'uploading' || abortCtrl.signal.aborted) {
          return
        }
        const idx = pendingIndices[cursor++]
        const start = idx * task.chunkSize
        const end = Math.min(start + task.chunkSize, file.size)
        const chunkLen = end - start
        const blob = file.slice(start, end)
        const buf = await blob.arrayBuffer()
        if (task.status !== 'uploading' || abortCtrl.signal.aborted) {
          return
        }
        const sha256 = await hashBuffer(buf)
        if (task.status !== 'uploading' || abortCtrl.signal.aborted) {
          return
        }

        try {
          inFlightBytes.set(idx, 0)
          await api.uploadChunk(
            init.upload_id,
            idx,
            blob,
            sha256,
            abortCtrl.signal,
            (loaded) => {
              inFlightBytes.set(idx, Math.min(loaded, chunkLen))
              recomputeProgress()
            },
          )
          inFlightBytes.delete(idx)
          completedNewBytes += chunkLen
          task.uploadedCount++
          recomputeProgress()
        } catch (err) {
          inFlightBytes.delete(idx)
          throw err
        }
      }
    }

    await Promise.all(
      Array.from({ length: Math.min(concurrency, Math.max(1, pendingIndices.length)) }, workerLoop),
    )

    if (task.status !== 'uploading' || abortCtrl.signal.aborted) return

    task.status = 'completing'
    task.uploadedBytes = file.size
    task.speedBytesPerSec = 0
    task.etaSeconds = 0

    await api.completeUpload(init.upload_id)
    onNotifyHandler?.(`"${file.name}" 上传并校验完成`, 'success')

    if (onCompletedHandler) {
      await onCompletedHandler(task)
    }

    fileMap.delete(task.localId)
    abortMap.delete(task.localId)
    tasks.value = tasks.value.filter((t) => t.localId !== task.localId)
  } catch (err: any) {
    if (err?.name === 'AbortError' || (task.status as UploadTaskStatus) === 'paused' || abortCtrl.signal.aborted) {
      return
    }
    task.status = 'error'
    task.speedBytesPerSec = 0
    task.etaSeconds = 0
    task.errorMessage = err?.message || '上传失败'
    onNotifyHandler?.(`"${file.name}" 上传失败: ${task.errorMessage}`, 'danger')
  }
}

export function useUploadManager() {
  const summary = computed(() => {
    const all = tasks.value
    const activeTasks = all.filter(
      (t) => t.status === 'hashing' || t.status === 'uploading' || t.status === 'completing',
    )
    const pausedCount = all.filter((t) => t.status === 'paused').length
    const interruptedCount = all.filter((t) => t.status === 'interrupted').length
    const errorCount = all.filter((t) => t.status === 'error').length
    const totalSpeed = activeTasks.reduce((acc, t) => acc + t.speedBytesPerSec, 0)
    const totalBytes = activeTasks.reduce((acc, t) => acc + t.sizeBytes, 0)
    const doneBytes = activeTasks.reduce((acc, t) => acc + t.uploadedBytes, 0)
    const overallPct = totalBytes > 0 ? Math.min(100, Math.round((doneBytes / totalBytes) * 100)) : 0
    const targetFolderId = activeTasks[0]?.folderId ?? all[0]?.folderId ?? null

    return {
      totalCount: all.length,
      activeCount: activeTasks.length,
      pausedCount,
      interruptedCount,
      errorCount,
      totalSpeed,
      overallPct,
      targetFolderId,
    }
  })

  function setHandlers(handlers: {
    onCompleted?: (task: UploadTask) => Promise<void> | void
    onNotify?: (message: string, color?: string) => void
  }) {
    onCompletedHandler = handlers.onCompleted ?? null
    onNotifyHandler = handlers.onNotify ?? null
  }

  function enqueueFiles(
    fileList: FileList | File[],
    folderId: number,
    folderName: string,
    username = '当前用户',
  ) {
    const files = Array.from(fileList)
    for (const f of files) {
      if (f.size <= 0) {
        onNotifyHandler?.(`文件 "${f.name}" 为空文件（0 字节），不支持上传`, 'warning')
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
        fileMap.set(existingInterrupted.localId, f)
        void runUploadTask(existingInterrupted)
        continue
      }

      const task = reactive<UploadTask>({
        localId: `loc-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        uploadId: null,
        folderId,
        folderName,
        username,
        fileName: f.name,
        sizeBytes: f.size,
        chunkSize: 8 * 1024 * 1024,
        totalChunks: 0,
        uploadedCount: 0,
        uploadedBytes: 0,
        status: 'hashing',
        speedBytesPerSec: 0,
        etaSeconds: 0,
        resumedFromChunkCount: 0,
        errorMessage: '',
      })
      fileMap.set(task.localId, f)
      tasks.value.unshift(task)
      void runUploadTask(task)
    }
  }

  async function syncActiveFromServer() {
    try {
      const active = await api.listActiveUploads(false)
      const activeIds = new Set(active.map((a) => a.upload_id))

      // Remove interrupted tasks that no longer exist on the server (e.g. cleaned by GC).
      tasks.value = tasks.value.filter(
        (t) => t.status !== 'interrupted' || (t.uploadId != null && activeIds.has(t.uploadId)),
      )

      for (const item of active) {
        const existing = tasks.value.find((t) => t.uploadId === item.upload_id)
        const approxBytes = Math.min(item.size_bytes, item.uploaded_chunks * item.chunk_size)
        if (!existing) {
          tasks.value.push(
            reactive<UploadTask>({
              localId: `srv-${item.upload_id}`,
              uploadId: item.upload_id,
              folderId: item.folder_id,
              folderName: item.folder_name,
              username: item.username,
              fileName: item.original_name,
              sizeBytes: item.size_bytes,
              chunkSize: item.chunk_size,
              totalChunks: item.total_chunks,
              uploadedCount: item.uploaded_chunks,
              uploadedBytes: approxBytes,
              status: 'interrupted',
              speedBytesPerSec: 0,
              etaSeconds: 0,
              resumedFromChunkCount: item.uploaded_chunks,
              errorMessage: '',
            }),
          )
        } else if (existing.status === 'interrupted') {
          existing.uploadedCount = item.uploaded_chunks
          existing.uploadedBytes = approxBytes
        }
      }
    } catch {
      // Ignore when unauthenticated
    }
  }

  function hasLocalFile(localId: string): boolean {
    return fileMap.has(localId)
  }

  function pauseTask(task: UploadTask) {
    task.status = 'paused'
    task.speedBytesPerSec = 0
    task.etaSeconds = 0
    abortMap.get(task.localId)?.abort()
  }

  function resumeTask(task: UploadTask, pickedFile?: File) {
    if (pickedFile) {
      fileMap.set(task.localId, pickedFile)
    }
    if (!fileMap.has(task.localId)) return
    void runUploadTask(task)
  }

  async function cancelTask(task: UploadTask) {
    abortMap.get(task.localId)?.abort()
    abortMap.delete(task.localId)
    fileMap.delete(task.localId)
    if (task.uploadId) {
      try {
        await api.cancelUpload(task.uploadId)
      } catch {
        // Ignore if already gone
      }
    }
    tasks.value = tasks.value.filter((t) => t.localId !== task.localId)
  }

  function clearAllOnLogout() {
    for (const ctrl of abortMap.values()) {
      ctrl.abort()
    }
    abortMap.clear()
    fileMap.clear()
    tasks.value = []
  }

  return {
    tasks,
    summary,
    setHandlers,
    enqueueFiles,
    syncActiveFromServer,
    hasLocalFile,
    pauseTask,
    resumeTask,
    cancelTask,
    clearAllOnLogout,
  }
}
