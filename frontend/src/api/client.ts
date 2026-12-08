export interface UserInfo {
  id: number
  username: string
  role: 'super_admin' | 'user'
  is_active: boolean
  created_at: number
  updated_at: number
}

export interface FolderPerm {
  can_download: boolean
  can_upload: boolean
  can_delete: boolean
}

export interface FolderView {
  id: number
  name: string
  description: string
  visibility: 'public' | 'private'
  file_count: number
  total_bytes: number
  permissions: FolderPerm
  created_at: number
  updated_at: number
}

export interface SubfolderView {
  id: number
  root_folder_id: number
  parent_id: number | null
  name: string
  file_count: number
  subfolder_count: number
  total_bytes: number
  created_at: number
  updated_at: number
}

export interface BreadcrumbItem {
  id: number | null
  name: string
}

export interface FileView {
  id: string
  folder_id: number
  subfolder_id: number | null
  subfolder_path?: string
  folder_name: string
  folder_visibility: 'public' | 'private'
  original_name: string
  size_bytes: number
  mime_type: string
  sha256: string
  integrity_status: 'verified_chunks' | 'verified_full'
  uploaded_by_name: string
  created_at: number
  can_download: boolean
  can_delete: boolean
}

export interface FileListResponse {
  items: FileView[]
  total: number
  page: number
  page_size: number
}

export interface ActiveUploadView {
  upload_id: string
  folder_id: number
  folder_name: string
  username: string
  original_name: string
  size_bytes: number
  chunk_size: number
  total_chunks: number
  uploaded_chunks: number
  created_at: number
  updated_at: number
  expires_at: number
}

export interface InitUploadResponse {
  upload_id: string
  original_name: string
  folder_id: number
  subfolder_id: number | null
  chunk_size: number
  total_chunks: number
  uploaded_chunks: number[]
  resumed: boolean
}

export interface PasswordPolicy {
  min_length: number
  require_uppercase: boolean
  require_lowercase: boolean
  require_digit: boolean
  require_special: boolean
  disallow_username: boolean
}

export interface BruteForcePolicy {
  ip_max_failures: number
  account_max_failures: number
  window_minutes: number
  lock_minutes: number
}

export interface LoginAttemptRecord {
  kind: 'ip' | 'account'
  target_key: string
  fail_count: number
  lock_level: number
  first_fail_at: number
  last_fail_at: number
  locked_until: number
  last_ip: string
  is_locked: boolean
}

export interface AdminSecurityOverview {
  password_policy: PasswordPolicy
  brute_force_policy: BruteForcePolicy
  attempts: LoginAttemptRecord[]
}

export interface AuditLogView {
  id: number
  actor_id: number | null
  actor_name: string
  action: string
  target_type: string
  target_id: string
  target_name: string
  detail: string
  ip_addr: string
  status: 'success' | 'failed' | 'blocked'
  item_count: number
  created_at: number
}

export interface AuditLogListResponse {
  items: AuditLogView[]
  total: number
  page: number
  page_size: number
}

export interface AuditLogItemView {
  id: number
  item_type: 'file' | 'subfolder' | string
  item_name: string
  item_path: string
  size_bytes: number
}

export interface AuditLogItemsResponse {
  audit: AuditLogView
  items: AuditLogItemView[]
  total: number
  page: number
  page_size: number
}

export interface FolderPermInput {
  folder_id: number
  folder_name?: string
  can_download: boolean
  can_upload: boolean
  can_delete: boolean
}

export interface UserWithPerms extends UserInfo {
  permissions: FolderPermInput[]
}

export interface DiskUsage {
  total_bytes: number
  used_bytes: number
  available_bytes: number
  min_free_bytes: number
  completed_files_bytes: number
  temp_chunks_bytes: number
  active_uploads_count: number
  expired_uploads_count: number
}

export interface SystemHealth {
  status: string
  https_mode: string
  max_file_size_bytes: number
  chunk_size_bytes: number
}

export class ApiError extends Error {
  code: string
  status: number
  constructor(status: number, code: string, message: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

async function request<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'same-origin',
    ...init,
  })
  const text = await res.text()
  let parsed: any = null
  if (text) {
    try {
      parsed = JSON.parse(text)
    } catch {
      throw new ApiError(res.status, 'INVALID_RESPONSE', text)
    }
  }
  if (!res.ok) {
    const errObj = parsed?.error
    throw new ApiError(
      res.status,
      errObj?.code || 'HTTP_ERROR',
      errObj?.message || `请求失败 (${res.status})`,
    )
  }
  return parsed?.data as T
}

export const api = {
  health: () => request<SystemHealth>('/api/system/health'),

  me: () => request<{ authenticated: boolean; user: UserInfo | null }>('/api/auth/me'),

  login: (username: string, password: string) =>
    request<{ user: UserInfo }>('/api/auth/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username, password }),
    }),

  logout: () =>
    request<{ logged_out: boolean }>('/api/auth/logout', { method: 'POST' }),

  changePassword: (old_password: string, new_password: string) =>
    request<{ updated: boolean }>('/api/auth/password', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ old_password, new_password }),
    }),

  listFolders: () => request<FolderView[]>('/api/folders'),

  createFolder: (payload: { name: string; description: string; visibility: 'public' | 'private' }) =>
    request<FolderView>('/api/folders', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  updateFolder: (id: number, payload: { name?: string; description?: string; visibility?: 'public' | 'private' }) =>
    request<FolderView>(`/api/folders/${id}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  deleteFolder: (id: number, force = false) =>
    request<{ deleted: boolean }>(`/api/folders/${id}?force=${force ? 'true' : 'false'}`, {
      method: 'DELETE',
    }),

  listSubfolders: (folderId: number, parentId?: number | null) => {
    const qs = new URLSearchParams({ folder_id: String(folderId) })
    if (parentId != null && parentId > 0) qs.set('parent_id', String(parentId))
    return request<{ subfolders: SubfolderView[]; breadcrumbs: BreadcrumbItem[] }>(`/api/subfolders?${qs.toString()}`)
  },

  createSubfolder: (payload: { folder_id: number; parent_id?: number | null; name: string }) =>
    request<SubfolderView>('/api/subfolders', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  ensureSubfolderPath: (payload: { folder_id: number; parent_id?: number | null; relative_path: string }) =>
    request<{ subfolder_id: number | null }>('/api/subfolders/ensure', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  updateSubfolder: (
    id: number,
    payload: { name?: string; target_folder_id?: number; target_parent_id?: number | null; move_to_root?: boolean },
  ) =>
    request<SubfolderView>(`/api/subfolders/${id}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  deleteSubfolder: (id: number) =>
    request<{ deleted: boolean }>(`/api/subfolders/${id}`, { method: 'DELETE' }),

  listFiles: (params: {
    folder_id?: number | null
    subfolder_id?: number | null
    q?: string
    start_time?: number | null
    end_time?: number | null
    sort_by?: 'created_at' | 'size_bytes' | 'original_name'
    order?: 'desc' | 'asc'
    page?: number
    page_size?: number
  }) => {
    const qs = new URLSearchParams()
    if (params.folder_id) qs.set('folder_id', String(params.folder_id))
    if (params.subfolder_id != null && params.subfolder_id > 0) qs.set('subfolder_id', String(params.subfolder_id))
    if (params.q?.trim()) qs.set('q', params.q.trim())
    if (params.start_time != null) qs.set('start_time', String(params.start_time))
    if (params.end_time != null) qs.set('end_time', String(params.end_time))
    if (params.sort_by) qs.set('sort_by', params.sort_by)
    if (params.order) qs.set('order', params.order)
    if (params.page) qs.set('page', String(params.page))
    if (params.page_size) qs.set('page_size', String(params.page_size))
    return request<FileListResponse>(`/api/files?${qs.toString()}`)
  },

  updateFile: (id: string, payload: { original_name?: string; folder_id?: number; subfolder_id?: number | null }) =>
    request<FileView>(`/api/files/${id}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  batchMoveFiles: (payload: {
    file_ids?: string[]
    subfolder_ids?: number[]
    target_folder_id: number
    target_subfolder_id?: number | null
  }) =>
    request<{ moved_count: number }>('/api/files/batch-move', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  deleteFile: (id: string) =>
    request<{ deleted: boolean }>(`/api/files/${id}`, { method: 'DELETE' }),

  batchDeleteFiles: (file_ids: string[], subfolder_ids: number[] = []) =>
    request<{ deleted_count: number }>('/api/files/batch-delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ file_ids, subfolder_ids }),
    }),

  downloadUrl: (id: string) => `/api/files/${id}/download`,

  triggerBatchDownload: (fileIds: string[], subfolderIds: number[] = []) => {
    const form = document.createElement('form')
    form.method = 'POST'
    form.action = '/api/files/batch-download'
    form.style.display = 'none'
    if (fileIds.length > 0) {
      const input = document.createElement('input')
      input.type = 'hidden'
      input.name = 'file_ids'
      input.value = fileIds.join(',')
      form.appendChild(input)
    }
    if (subfolderIds.length > 0) {
      const subInput = document.createElement('input')
      subInput.type = 'hidden'
      subInput.name = 'subfolder_ids'
      subInput.value = subfolderIds.join(',')
      form.appendChild(subInput)
    }
    document.body.appendChild(form)
    form.submit()
    document.body.removeChild(form)
  },

  listActiveUploads: (all = false) =>
    request<ActiveUploadView[]>(`/api/uploads/active?all=${all ? 'true' : 'false'}`),

  initUpload: (payload: {
    folder_id: number
    subfolder_id?: number | null
    relative_path?: string
    original_name: string
    size_bytes: number
    file_fingerprint: string
    batch_id?: string
    batch_label?: string
  }) =>
    request<InitUploadResponse>('/api/uploads/init', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  uploadChunk: (
    uploadId: string,
    chunkIndex: number,
    blob: Blob,
    sha256Hex: string,
    signal?: AbortSignal,
    onProgress?: (loadedBytes: number) => void,
  ) =>
    new Promise<{ chunk_index: number; size_bytes: number; sha256: string }>((resolve, reject) => {
      if (signal?.aborted) {
        reject(new DOMException('Aborted', 'AbortError'))
        return
      }
      const xhr = new XMLHttpRequest()
      xhr.open('PUT', `/api/uploads/${uploadId}/chunks/${chunkIndex}`, true)
      xhr.withCredentials = true
      xhr.setRequestHeader('X-Chunk-SHA256', sha256Hex)
      xhr.setRequestHeader('Content-Type', 'application/octet-stream')

      const cleanup = () => {
        signal?.removeEventListener('abort', onAbort)
      }
      const onAbort = () => {
        xhr.abort()
      }
      signal?.addEventListener('abort', onAbort, { once: true })

      xhr.upload.onprogress = (ev) => {
        if (ev.lengthComputable) {
          onProgress?.(ev.loaded)
        }
      }

      xhr.onload = () => {
        cleanup()
        const text = xhr.responseText || ''
        let parsed: any = null
        if (text) {
          try {
            parsed = JSON.parse(text)
          } catch {
            reject(new ApiError(xhr.status, 'INVALID_RESPONSE', text))
            return
          }
        }
        if (xhr.status < 200 || xhr.status >= 300) {
          const errObj = parsed?.error
          reject(
            new ApiError(
              xhr.status,
              errObj?.code || 'CHUNK_ERROR',
              errObj?.message || `分片上传失败 (${xhr.status})`,
            ),
          )
          return
        }
        resolve(parsed?.data as { chunk_index: number; size_bytes: number; sha256: string })
      }

      xhr.onerror = () => {
        cleanup()
        reject(new ApiError(0, 'NETWORK_ERROR', '网络异常，分片上传中断'))
      }

      xhr.onabort = () => {
        cleanup()
        reject(new DOMException('Aborted', 'AbortError'))
      }

      xhr.send(blob)
    }),

  completeUpload: (uploadId: string) =>
    request<FileView>(`/api/uploads/${uploadId}/complete`, { method: 'POST' }),

  cancelUpload: (uploadId: string) =>
    request<{ cancelled: boolean }>(`/api/uploads/${uploadId}`, { method: 'DELETE' }),

  adminStorage: () => request<DiskUsage>('/api/admin/storage'),

  adminGC: (all_stale = false) =>
    request<{ cleaned_sessions: number; freed_bytes: number }>('/api/admin/uploads/gc', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ all_stale }),
    }),

  listUsers: () => request<UserWithPerms[]>('/api/admin/users'),

  createUser: (payload: {
    username: string
    password: string
    is_active: boolean
    permissions: FolderPermInput[]
  }) =>
    request<UserWithPerms>('/api/admin/users', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  updateUser: (
    id: number,
    payload: { password?: string; is_active?: boolean; permissions?: FolderPermInput[] },
  ) =>
    request<{ updated: boolean }>(`/api/admin/users/${id}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  deleteUser: (id: number) =>
    request<{ deleted: boolean }>(`/api/admin/users/${id}`, { method: 'DELETE' }),

  getPasswordPolicy: () => request<PasswordPolicy>('/api/system/password-policy'),

  getAdminSecurity: () => request<AdminSecurityOverview>('/api/admin/security'),

  updateSecurityPolicy: (payload: {
    password_policy?: PasswordPolicy
    brute_force_policy?: BruteForcePolicy
  }) =>
    request<{ password_policy: PasswordPolicy; brute_force_policy: BruteForcePolicy }>(
      '/api/admin/security/policy',
      {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      },
    ),

  unlockSecurity: (payload: { kind?: 'ip' | 'account'; target_key?: string; unlock_all?: boolean }) =>
    request<{ cleared: number }>('/api/admin/security/unlock', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    }),

  listAuditLogs: (params: {
    q?: string
    action?: string
    status?: string
    start_time?: number | null
    end_time?: number | null
    page?: number
    page_size?: number
  }) => {
    const qs = buildAuditFilterQS(params)
    if (params.page) qs.set('page', String(params.page))
    if (params.page_size) qs.set('page_size', String(params.page_size))
    return request<AuditLogListResponse>(`/api/admin/audit-logs?${qs.toString()}`)
  },

  auditLogsExportUrl: (params: {
    q?: string
    action?: string
    status?: string
    start_time?: number | null
    end_time?: number | null
  }) => {
    const qs = buildAuditFilterQS(params).toString()
    return qs ? `/api/admin/audit-logs/export?${qs}` : '/api/admin/audit-logs/export'
  },

  listAuditLogItems: (
    auditId: number,
    params: { q?: string; page?: number; page_size?: number } = {},
  ) => {
    const qs = new URLSearchParams()
    if (params.q?.trim()) qs.set('q', params.q.trim())
    if (params.page) qs.set('page', String(params.page))
    if (params.page_size) qs.set('page_size', String(params.page_size))
    return request<AuditLogItemsResponse>(`/api/admin/audit-logs/${auditId}/items?${qs.toString()}`)
  },

  auditLogItemsExportUrl: (auditId: number, q?: string) => {
    const qs = new URLSearchParams()
    if (q?.trim()) qs.set('q', q.trim())
    const s = qs.toString()
    return s ? `/api/admin/audit-logs/${auditId}/items/export?${s}` : `/api/admin/audit-logs/${auditId}/items/export`
  },
}

function buildAuditFilterQS(params: {
  q?: string
  action?: string
  status?: string
  start_time?: number | null
  end_time?: number | null
}): URLSearchParams {
  const qs = new URLSearchParams()
  if (params.q?.trim()) qs.set('q', params.q.trim())
  if (params.action) qs.set('action', params.action)
  if (params.status) qs.set('status', params.status)
  if (params.start_time != null) qs.set('start_time', String(params.start_time))
  if (params.end_time != null) qs.set('end_time', String(params.end_time))
  return qs
}
