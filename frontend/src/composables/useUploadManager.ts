import { computed, reactive, ref } from 'vue'
import { api } from '../api/client'
import HashWorker from '../workers/hash.worker?worker'

export type UploadTaskStatus =
  | 'queued'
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
  subfolderId: number | null
  relativePath: string
  batchId: string
  batchLabel: string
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

export interface EnqueueUploadEntry {
  file: File
  relativePath?: string
}

const MAX_CONCURRENT_FILES = 3
const MAX_CHUNK_RETRIES = 3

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

async function sleepWithAbort(ms: number, signal: AbortSignal): Promise<void> {
  if (signal.aborted) {
    throw new DOMException('Aborted', 'AbortError')
  }
  await new Promise<void>((resolve, reject) => {
    const timer = window.setTimeout(() => {
      signal.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    const onAbort = () => {
      window.clearTimeout(timer)
      reject(new DOMException('Aborted', 'AbortError'))
    }
    signal.addEventListener('abort', onAbort, { once: true })
  })
}

async function uploadChunkWithRetry(
  uploadId: string,
  idx: number,
  blob: Blob,
  sha256: string,
  signal: AbortSignal,
  onProgress: (loadedBytes: number) => void,
) {
  let attempt = 0
  while (true) {
    try {
      return await api.uploadChunk(uploadId, idx, blob, sha256, signal, onProgress)
    } catch (err: any) {
      if (err?.name === 'AbortError' || signal.aborted) {
        throw err
      }
      const isRetryable = err?.code === 'NETWORK_ERROR' || err?.status === 0 || (err?.status >= 500 && err?.status < 600)
      attempt++
      if (!isRetryable || attempt >= MAX_CHUNK_RETRIES) {
        throw err
      }
      await sleepWithAbort(400 * Math.pow(2, attempt - 1), signal)
    }
  }
}

function pumpUploadQueue() {
  const activeCount = tasks.value.filter(
    (t) => t.status === 'hashing' || t.status === 'uploading' || t.status === 'completing',
  ).length
  const slots = MAX_CONCURRENT_FILES - activeCount
  if (slots <= 0) return

  const queued = tasks.value.filter((t) => t.status === 'queued' && fileMap.has(t.localId))
  for (let i = 0; i < Math.min(slots, queued.length); i++) {
    void runUploadTask(queued[i])
  }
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
      subfolder_id: task.subfolderId,
      relative_path: task.relativePath || undefined,
      original_name: file.name,
      size_bytes: file.size,
      file_fingerprint: fingerprint,
      batch_id: task.batchId || undefined,
      batch_label: task.batchLabel || undefined,
    })
    if (abortCtrl.signal.aborted) return

    task.uploadId = init.upload_id
    task.fileName = init.original_name || task.fileName
    task.subfolderId = init.subfolder_id ?? task.subfolderId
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
          await uploadChunkWithRetry(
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

    if (pendingIndices.length > 0) {
      await Promise.all(
        Array.from({ length: Math.min(concurrency, pendingIndices.length) }, workerLoop),
      )
    }

    if (task.status !== 'uploading' || abortCtrl.signal.aborted) return

    task.status = 'completing'
    task.uploadedBytes = file.size
    task.speedBytesPerSec = 0
    task.etaSeconds = 0

    await api.completeUpload(init.upload_id)

    if (onCompletedHandler) {
      await onCompletedHandler(task)
    }

    fileMap.delete(task.localId)
    abortMap.delete(task.localId)
    tasks.value = tasks.value.filter((t) => t.localId !== task.localId)
    pumpUploadQueue()
  } catch (err: any) {
    if (err?.name === 'AbortError' || (task.status as UploadTaskStatus) === 'paused' || abortCtrl.signal.aborted) {
      pumpUploadQueue()
      return
    }
    task.status = 'error'
    task.speedBytesPerSec = 0
    task.etaSeconds = 0
    task.errorMessage = err?.message || '上传失败'
    onNotifyHandler?.(`"${task.fileName}" 上传失败: ${task.errorMessage}`, 'danger')
    pumpUploadQueue()
  }
}

export function useUploadManager() {
  const summary = computed(() => {
    const all = tasks.value
    const activeTasks = all.filter(
      (t) => t.status === 'queued' || t.status === 'hashing' || t.status === 'uploading' || t.status === 'completing',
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

  function enqueueEntries(
    entries: EnqueueUploadEntry[],
    folderId: number,
    folderName: string,
    subfolderId: number | null = null,
    username = '当前用户',
  ) {
    const isBatch = entries.length > 1 || entries.some((e) => Boolean(e.relativePath?.trim()))
    let batchId = ''
    let batchLabel = ''
    if (isBatch && entries.length > 0) {
      batchId = `b-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`
      const topFolders = Array.from(
        new Set(
          entries
            .map((e) => (e.relativePath || '').trim().split('/').filter(Boolean)[0] || '')
            .filter(Boolean),
        ),
      )
      if (topFolders.length === 1 && entries.every((e) => Boolean(e.relativePath?.trim()))) {
        batchLabel = topFolders[0]
      } else if (topFolders.length > 1) {
        batchLabel = `${topFolders[0]} 等 ${topFolders.length} 个文件夹`
      } else {
        batchLabel = `批量上传 (${entries.length} 项)`
      }
    }

    for (const entry of entries) {
      const f = entry.file
      const relPath = (entry.relativePath || '').trim()
      if (f.size < 0) continue

      const existingInterrupted = tasks.value.find(
        (t) =>
          t.status === 'interrupted' &&
          t.folderId === folderId &&
          t.fileName === f.name &&
          t.sizeBytes === f.size,
      )
      if (existingInterrupted) {
        fileMap.set(existingInterrupted.localId, f)
        existingInterrupted.status = 'queued'
        continue
      }

      const task = reactive<UploadTask>({
        localId: `loc-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        uploadId: null,
        folderId,
        subfolderId,
        relativePath: relPath,
        batchId,
        batchLabel,
        folderName,
        username,
        fileName: f.name,
        sizeBytes: f.size,
        chunkSize: 8 * 1024 * 1024,
        totalChunks: 0,
        uploadedCount: 0,
        uploadedBytes: 0,
        status: 'queued',
        speedBytesPerSec: 0,
        etaSeconds: 0,
        resumedFromChunkCount: 0,
        errorMessage: '',
      })
      fileMap.set(task.localId, f)
      tasks.value.push(task)
    }
    pumpUploadQueue()
  }

  function enqueueFiles(
    fileList: FileList | File[],
    folderId: number,
    folderName: string,
    subfolderId: number | null = null,
    username = '当前用户',
  ) {
    const entries: EnqueueUploadEntry[] = Array.from(fileList).map((file) => {
      const rel = (file as File & { webkitRelativePath?: string }).webkitRelativePath || ''
      let dirPath = ''
      if (rel && rel.includes('/')) {
        const idx = rel.lastIndexOf('/')
        dirPath = idx > 0 ? rel.slice(0, idx) : ''
      }
      return { file, relativePath: dirPath }
    })
    enqueueEntries(entries, folderId, folderName, subfolderId, username)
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
              subfolderId: null,
              relativePath: '',
              batchId: '',
              batchLabel: '',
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
    pumpUploadQueue()
  }

  function resumeTask(task: UploadTask, pickedFile?: File) {
    if (pickedFile) {
      fileMap.set(task.localId, pickedFile)
    }
    if (!fileMap.has(task.localId)) return
    task.status = 'queued'
    pumpUploadQueue()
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
    pumpUploadQueue()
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
    enqueueEntries,
    enqueueFiles,
    syncActiveFromServer,
    hasLocalFile,
    pauseTask,
    resumeTask,
    cancelTask,
    clearAllOnLogout,
  }
}
