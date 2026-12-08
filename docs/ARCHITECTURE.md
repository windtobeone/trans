# Trans 局域网安全文件传输系统 — 项目开发架构文档与 API 契约

> 版本：v1.1.0  
> 状态：已定稿（文档先行，前后端及容器配置须与本文档保持 100% 同步）

---

## 1. 系统定位与核心需求映射

Trans 是一个面向局域网的**多权限安全文件传输 Web 服务**，支持：
1. **便捷传输**：支持浏览器全区拖拽上传与文件选择上传，已上传文件随时提供高速下载及批量打包下载。
2. **传输与存储安全**：默认通过自签名 HTTPS（TLS）提供传输加密并解锁浏览器硬件加速 WebCrypto；后端实施会话认证、登录防爆破、UUID 物理隔离防路径穿越、`Content-Disposition: attachment` + `nosniff` 防 XSS、磁盘安全水位线熔断保护。
3. **RBAC + 目录级 ACL 权限模型与空间内多级子目录**：
   - **未登录普通访客**：免登录访问，仅可见 `public` 公开目录及其下多级子目录，仅可浏览、筛选与下载。
   - **已登录普通用户**：除 `public` 目录外，仅可见并按超级管理员授予的顶级目录空间权限位（`can_download` / `can_upload` / `can_delete`）操作对应授权空间及其下全部多级子目录（子目录自动继承所属顶级目录空间权限）。
   - **超级管理员（`super_admin`）**：拥有全部目录空间及子目录的完全控制权、用户与权限矩阵管理、目录创建/属性切换、系统存储治理、未完成分片清理以及「安全与审计」配置（自定义密码复杂度策略、防爆破统计与解锁、操作审计日志）。
4. **20 GB 单文件上限、文件夹树上传与断电续传**：
   - 基于同一持久化挂载卷内的 **`WriteAt` 偏移直写 + `fsync` + SQLite WAL（`synchronous=FULL`）分片状态表 + 原子 `rename`**。
   - 消除传统分片合并带来的 2 倍磁盘空间膨胀与合并阶段断电损坏风险；断电或容器重启后，已落盘分片全部保留，客户端重连/重新选择原文件即可秒级跳过已传分片继续传输；下载全面支持 HTTP `Range`（`206 Partial Content`）。
   - 支持本地文件夹选择（`webkitdirectory`）与拖拽文件夹树（`webkitGetAsEntry` 递归解析），上传时按 `relative_path` 自动幂等建树；同名文件冲突默认自动重命名（`name(1).ext`）；支持文件与文件夹混合流式 ZIP 打包下载并完整保留目录层级。
5. **海量文件精准筛选**：基于 SQLite B-Tree 索引支持目录过滤、文件名模糊检索、起止时间范围（及快捷时间段）筛选、多字段排序与分页加载。
6. **Vuestic UI + 暖米纸护眼界面**：基于 Vue 3 + `vuestic-ui` 落地现代极简工作台布局，采用暖米纸低眩光护眼配色（兼顾深色模式切换）。

---

## 2. 技术栈与目录结构

- **后端**：Go 1.26 + `modernc.org/sqlite`（无 CGO 纯 Go SQLite 驱动，完美支持 `arm64`/`amd64` 静态交叉编译）+ `golang.org/x/crypto/bcrypt`
- **前端**：Vue 3 + TypeScript + Vite + `vuestic-ui` + `lucide-vue-next` + `material-design-icons-iconfont`（全资源本地打包，零外网 CDN 依赖）+ Web Worker（分片 `SHA-256` 计算，支持 `crypto.subtle` 与纯 TS 降级兜底）
- **网关与容器化**：Docker Compose（`trans-app` 应用容器 + `trans-gateway` Caddy 2 TLS 反向代理容器，支持自签名 HTTPS、自定义证书或纯 HTTP 切换）

```text
/root/Trans
├── docs/
│   └── ARCHITECTURE.md          # 本架构与 API 契约文档
├── backend/
│   ├── go.mod
│   ├── cmd/server/main.go
│   └── internal/
│       ├── config/config.go
│       ├── db/db.go
│       ├── auth/auth.go
│       ├── storage/storage.go
│       ├── middleware/auth.go
│       ├── handler/
│       │   ├── auth.go
│       │   ├── folders.go
│       │   ├── subfolders.go
│       │   ├── users.go
│       │   ├── files.go
│       │   ├── uploads.go
│       │   ├── security.go
│       │   └── system.go
│       └── server/router.go
├── frontend/
│   ├── package.json
│   ├── vite.config.ts
│   ├── tsconfig.json
│   ├── index.html
│   └── src/
│       ├── main.ts
│       ├── App.vue
│       ├── vite-env.d.ts
│       ├── styles/theme.css
│       ├── api/client.ts
│       ├── workers/hash.worker.ts
│       ├── composables/useUploadManager.ts
│       ├── utils/
│       │   ├── format.ts
│       │   └── passwordPolicy.ts
│       └── components/
│           ├── TopNavbar.vue
│           ├── SidebarNav.vue
│           ├── FileWorkspace.vue
│           ├── LoginModal.vue
│           └── AdminConsole.vue
├── docker/
│   ├── Dockerfile
│   └── gateway-entrypoint.sh
├── docker-compose.yml
├── .dockerignore
├── .env.example
└── .gitignore
```

---

## 3. 持久化目录与断电续传引擎设计

### 3.1 单一数据卷规范
容器内所有持久化数据统一挂载到 `/data`（**`tmp/` 与 `files/` 必须位于同一宿主机文件系统分区内**）：
- `/data/db/trans.db`（及 `-wal`、`-shm`）：SQLite 数据库文件
- `/data/tmp/<upload_id>.part`：进行中的分片直写临时文件
- `/data/files/<prefix>/<file_id>.bin`：已完结可供下载的物理文件

### 3.2 20 GB 分片与抗断电状态机
- **单文件上限**：`MAX_FILE_SIZE_BYTES = 21474836480`（20 GiB），默认分片大小 `CHUNK_SIZE_BYTES = 8388608`（8 MiB，最大 2560 片）。
- **上传流程**：
  1. **握手初始化（`POST /api/uploads/init`）**：
     - 校验用户对该目录拥有 `can_upload` 权限。
     - 校验 `size_bytes`（`1 <= size_bytes <= 20 GiB`）与磁盘可用空间（当前可用空间须大于 `MIN_FREE_BYTES`，默认 `4 GiB`；对于新任务还需检查剩余空间减去安全阈值是否足以容纳）。
     - 若传入的 `(user_id, folder_id, original_name, size_bytes, file_fingerprint)` 匹配到一个状态为 `uploading` 且未过期的已有任务，则直接复用该 `upload_id` 并返回其 `uploaded_chunks` 列表实现**断点续传**；否则新建 `upload_sessions` 记录并在 `tmp/` 创建空临时文件。
  2. **分片直写（`PUT /api/uploads/{id}/chunks/{index}`）**：
     - 请求头必须携带 `X-Chunk-SHA256`（64 位小写十六进制）。
     - 服务端读取分片体（限制不超过期望分片字节数），实时计算 SHA-256；校验不匹配直接返回 `400 CHUNK_CHECKSUM_MISMATCH`。
     - 使用 `file.WriteAt(data, offset)` 写入 `/data/tmp/<id>.part` 对应字节偏移（多片并发写入互不干扰），随后执行 **`file.Sync()` (`fsync`)**。
     - 最后在 SQLite（`WAL` + `PRAGMA synchronous = FULL`）中 `INSERT OR REPLACE INTO upload_chunks`。
     - *断电安全性*：若在 `WriteAt`/`fsync` 与数据库提交之间断电，该分片未入库，恢复时由客户端重传同一偏移覆盖；若已入库，则磁盘块与数据库均已持久化，无需重传。
  3. **零拷贝完结（`POST /api/uploads/{id}/complete`）**：
     - 加任务级互斥锁，校验 `COUNT(upload_chunks) == total_chunks` 且临时文件大小等于 `size_bytes`。
     - 校验通过后执行 `fsync`，计算基于各分片 SHA-256 序列的确定性摘要（Merkle/清单摘要，毫秒级完成；对于 `<= 256 MiB` 的文件同时计算整文件 SHA-256），随后调用 `os.Rename` 将临时文件原子移动至 `/data/files/<prefix>/<file_id>.bin`（同分区 $O(1)$ 零双倍空间），事务内写入 `files` 表并将 `upload_sessions.status` 更新为 `completed`。
     - 若文件 `> 256 MiB`，后台异步协程读取正式文件计算完整 `SHA-256` 并回填 `files.sha256` 与 `integrity_status = 'verified_full'`（此时文件已可立即下载，且所有分片均已过 `SHA-256` 校验）。

### 3.3 磁盘水位线与僵尸分片治理
- 后台每 1 小时自动扫描过期的 `upload_sessions`（默认 7 天过期），删除对应 `tmp/*.part` 文件与数据库记录。
- 管理员可在控制台实时查看磁盘容量与未完成分片占用，并一键清理过期或指定未完成任务。

---

## 4. 数据库 Schema（SQLite WAL）

初始化时固定执行：
```sql
PRAGMA journal_mode = WAL;
PRAGMA synchronous = FULL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;
```

核心表结构：
1. `users`: `id`, `username` (UNIQUE), `password_hash`, `role` (`super_admin` | `user`), `is_active`, `created_at`, `updated_at`
2. `sessions`: `id` (TEXT PK), `user_id` (FK), `expires_at`, `created_at`, `ip_addr`, `user_agent`
3. `folders`: `id`, `name` (UNIQUE), `description`, `visibility` (`public` | `private`), `created_by`, `created_at`, `updated_at`（顶级目录空间，对应权限矩阵授权单元）
4. `subfolders`: `id`, `root_folder_id` (FK `folders`), `parent_id` (FK `subfolders`, 可空), `name`, `created_by`, `created_at`, `updated_at`（空间内多级子目录，继承 `root_folder_id` 权限，同一父目录下名称不区分大小写唯一）
5. `folder_permissions`: `(user_id, folder_id)` PK, `can_download`, `can_upload`, `can_delete`
6. `files`: `id` (UUID PK), `folder_id` (FK `folders`), `subfolder_id` (FK `subfolders`, 可空), `original_name`, `storage_key` (UNIQUE), `size_bytes`, `mime_type`, `sha256`, `integrity_status` (`verified_chunks` | `verified_full`), `uploaded_by`, `uploaded_by_name`, `created_at`
7. `upload_sessions`: `id` (UUID PK), `folder_id` (FK `folders`), `subfolder_id` (FK `subfolders`, 可空), `user_id` (FK), `original_name`, `size_bytes`, `chunk_size`, `total_chunks`, `file_fingerprint`, `temp_path`, `batch_id`, `batch_label`, `status` (`uploading` | `completing` | `completed` | `expired`), `created_at`, `updated_at`, `expires_at`
8. `upload_chunks`: `(upload_id, chunk_index)` PK, `size_bytes`, `sha256`, `created_at`
9. `system_settings`: `key` (TEXT PK), `value` (JSON), `updated_at`（存储 `password_policy`、`brute_force_policy`）
10. `login_attempts`: `(kind, target_key)` PK (`kind` = `'ip'` | `'account'`), `fail_count`, `lock_level`, `first_fail_at`, `last_fail_at`, `locked_until`, `last_ip`（持久化双维度防爆破计数与递增冷却状态）
11. `audit_logs`: `id`, `actor_id`, `actor_name`, `action`, `target_type`, `target_id`, `target_name`, `detail`, `ip_addr`, `status` (`success` | `failed` | `blocked`), `batch_id`, `batch_file_count`, `batch_total_bytes`, `created_at`
12. `audit_log_items`: `id`, `audit_id` (FK `audit_logs` `ON DELETE CASCADE`), `item_type` (`file` | `subfolder`), `item_name`, `item_path`, `size_bytes`（为批量操作保留全量不可截断的文件/目录清单，主列表保持单行摘要、弹窗按需分页查询并支持外层检索联动命中）

核心索引：
- `idx_subfolders_root_top ON subfolders(root_folder_id, name COLLATE NOCASE) WHERE parent_id IS NULL`
- `idx_subfolders_parent_name ON subfolders(parent_id, name COLLATE NOCASE) WHERE parent_id IS NOT NULL`
- `idx_subfolders_parent ON subfolders(root_folder_id, parent_id)`
- `idx_files_folder_created ON files(folder_id, created_at DESC)`
- `idx_files_subfolder ON files(folder_id, subfolder_id, created_at DESC)`
- `idx_files_created ON files(created_at DESC)`
- `idx_files_name ON files(original_name COLLATE NOCASE)`
- `idx_upload_resume ON upload_sessions(user_id, folder_id, subfolder_id, file_fingerprint, status)`
- `idx_audit_created ON audit_logs(created_at DESC)`
- `idx_audit_batch ON audit_logs(actor_id, batch_id) WHERE batch_id != ''`（支持文件夹/批量上传原地聚合为单条审计记录）
- `idx_audit_items_audit ON audit_log_items(audit_id, id)` 与 `idx_audit_items_name ON audit_log_items(item_name COLLATE NOCASE)`

默认初始化数据（仅当表为空时创建）：
- 超级管理员：用户名 `TRANS_ADMIN_USER`（默认 `admin`），密码 `TRANS_ADMIN_PASSWORD`（默认读取环境变量；若未配置则生成随机密码并打印到启动日志）
- 默认目录：`公共共享`（`visibility = 'public'`）与 `私有空间`（`visibility = 'private'`）

---

## 5. REST API 契约规范

### 5.1 通用响应格式
- 成功响应：`{"data": ...}`（下载流、Range 响应除外）
- 错误响应：`{"error": {"code": "STRING_CODE", "message": "人类可读提示"}}`
- 会话 Cookie：`trans_session`（`HttpOnly`, `SameSite=Lax`, `Path=/`, HTTPS 时自动标记 `Secure`）

### 5.2 认证与当前用户（`/api/auth`）
| 方法与路径 | 权限 | 说明 |
| :--- | :--- | :--- |
| `POST /api/auth/login` | 公开（双维度防爆破） | 请求 `{username, password}`；不限制登录来源网段；仅当直连来源为受信任本地/内网反代时采信 `X-Forwarded-For`；实施 IP + 账号双维度持久化防爆破及递增冷却；成功清除失败计数写 Cookie |
| `POST /api/auth/logout` | 公开/已登录 | 销毁服务端会话并清除 Cookie |
| `GET /api/auth/me` | 公开 | 返回当前认证态：`{authenticated, user?}` |
| `PUT /api/auth/password` | 已登录 | 请求 `{old_password, new_password}`，按当前动态 `password_policy` 校验复杂度后修改当前账号密码 |

### 5.3 目录空间与子目录接口（`/api/folders` & `/api/subfolders`）
| 方法与路径 | 权限 | 说明 |
| :--- | :--- | :--- |
| `GET /api/folders` | 公开（按身份过滤） | 返回当前用户可见的顶级目录空间列表，含当前用户对每个空间的有效权限 `{can_download, can_upload, can_delete}` 与全树文件计数/占用大小 |
| `POST /api/folders` | `super_admin` | 创建顶级目录空间 `{name, description, visibility}` |
| `PATCH /api/folders/{id}` | `super_admin` | 修改顶级目录名、描述或切换 `public`/`private` |
| `DELETE /api/folders/{id}` | `super_admin` | 删除空目录（或带 `?force=true` 级联删除空间及其所有子目录、文件与物理文件），记录空间名称并将连带删除的文件与子目录全量写入 `audit_log_items` |
| `GET /api/subfolders` | 对应空间可见 | 查询参数 `folder_id`（必填）与 `parent_id`（可选）；返回 `{subfolders, breadcrumbs}` |
| `POST /api/subfolders` | 对应空间 `can_upload` | 创建子目录 `{folder_id, parent_id?, name}` |
| `POST /api/subfolders/ensure` | 对应空间 `can_upload` | 幂等按相对路径创建子目录 `{folder_id, parent_id?, relative_path}`（用于拖拽空文件夹建树） |
| `PATCH /api/subfolders/{id}` | 源空间 `can_delete`（跨空间移动还需目标空间 `can_upload`） | 重命名或移动子目录 `{name?, target_folder_id?, target_parent_id?}`（禁止移入自身或后代子目录） |
| `DELETE /api/subfolders/{id}` | 对应空间 `can_delete` | 递归删除子目录及其内部全部后代子目录、文件记录与物理文件，并将整棵子树明细写入 `audit_log_items` |

### 5.4 文件查询、下载、整理与删除（`/api/files`）
| 方法与路径 | 权限 | 说明 |
| :--- | :--- | :--- |
| `GET /api/files` | 公开（SQL 层严格权限过滤） | 查询参数：`folder_id`（可选，不传则查全部可见空间）、`subfolder_id`（可选，传 `0` 或不传且无 `q` 时查该空间根目录；传正整数时查对应子目录；存在 `q` 搜索时递归检索含子目录并在结果返回 `subfolder_path`）、`q`、`start_time` / `end_time`、`sort_by`、`order`、`page`、`page_size` |
| `GET /api/files/{id}/download` | 对应目录 `can_download` | 支持 HTTP `Range` / `206 Partial Content`；响应头固定 `Content-Disposition: attachment` 与 `X-Content-Type-Options: nosniff` |
| `POST /api/files/batch-download` | 对应所有文件/目录 `can_download` | 请求 `{file_ids?: string[], subfolder_ids?: number[]}`（或表单提交 `file_ids`、`subfolder_ids`），流式打包未压缩 ZIP 输出；选中子目录时递归遍历并保留完整相对目录路径 |
| `PATCH /api/files/{id}` | 源空间 `can_delete`（移动还需目标空间 `can_upload`） | 重命名或移动单个文件 `{original_name?, folder_id?, subfolder_id?}`；仅更新数据库元数据与 MIME 类型，物理 UUID 文件零拷贝 |
| `POST /api/files/batch-move` | 所有源文件 `can_delete` + 目标空间 `can_upload` | 请求 `{file_ids?: string[], subfolder_ids?: number[], target_folder_id: number, target_subfolder_id?: number}`，事务校验后批量移动 |
| `DELETE /api/files/{id}` | 对应空间 `can_delete`（或 `super_admin`） | 删除数据库记录并移除物理文件 |
| `POST /api/files/batch-delete` | 对应所有文件/目录 `can_delete`（或 `super_admin`） | 请求 `{file_ids?: string[], subfolder_ids?: number[]}`，事务校验权限后原子批量删除文件与子目录树，并合并记录单条 `batch_delete` 审计日志与全量 `audit_log_items` 明细 |

### 5.5 断点续传与同名自动重命名（`/api/uploads`）
| 方法与路径 | 权限 | 说明 |
| :--- | :--- | :--- |
| `GET /api/uploads/active` | 已登录（仅返回本人未完成任务，超管可传 `?all=true`） | 返回状态为 `uploading` 的任务及其已传分片数、进度，用于刷新/断电重启后引导恢复 |
| `POST /api/uploads/init` | 对应空间 `can_upload` | 请求 `{folder_id, subfolder_id?, relative_path?, original_name, size_bytes, file_fingerprint, batch_id?, batch_label?}`；支持 `size_bytes >= 0`（含 0 字节文件）；按 `relative_path` 自动幂等创建子目录；若存在同名文件则自动重命名为 `name(1).ext`；返回 `{upload_id, original_name, folder_id, subfolder_id, chunk_size, total_chunks, uploaded_chunks, resumed}` |
| `GET /api/uploads/{id}` | 任务所有者或超管 | 查询某任务的最新 `uploaded_chunks` 状态 |
| `PUT /api/uploads/{id}/chunks/{index}` | 任务所有者 | 请求头含 `X-Chunk-SHA256`，请求体为原始二进制分片；服务端校验哈希 + `WriteAt` + `fsync` + 入库 |
| `POST /api/uploads/{id}/complete` | 任务所有者 | 校验全部分片到齐（支持 0 字节文件直通完结），再次确认同名自动重命名，执行原子 `rename` 与入库，返回完整文件元数据；若携带 `batch_id`（文件夹/批量上传）则将同一批次完结文件原地聚合更新为 1 条 `upload_batch` 审计摘要，避免数千文件刷屏 |
| `DELETE /api/uploads/{id}` | 任务所有者或超管 | 取消上传并清理临时文件与分片记录 |

### 5.6 用户权限、安全策略、审计与系统治理（`/api/admin` & `/api/system`）
| 方法与路径 | 权限 | 说明 |
| :--- | :--- | :--- |
| `GET /api/system/health` | 公开 | 服务健康检查 `{status: "ok", https_mode, max_file_size_bytes, chunk_size_bytes}` |
| `GET /api/system/password-policy` | 公开 | 返回当前密码复杂度策略 `{min_length (1~64), require_uppercase, require_lowercase, require_digit, require_special, disallow_username}` |
| `GET /api/admin/storage` | `super_admin` | 磁盘总容量、已用、可用、安全保留阈值、正式文件占用、临时分片占用、未完成任务数 |
| `POST /api/admin/uploads/gc` | `super_admin` | 清理过期未完成分片（可选 `all_stale=true` 强制清理全部超期任务） |
| `GET /api/admin/users` | `super_admin` | 用户列表（含各自顶级目录权限矩阵） |
| `POST /api/admin/users` | `super_admin` | 创建普通用户 `{username, password, is_active, permissions}`，密码按当前动态 `password_policy` 校验 |
| `PATCH /api/admin/users/{id}` | `super_admin` | 更新用户状态、按 `password_policy` 重置密码或全量更新其目录权限矩阵 |
| `DELETE /api/admin/users/{id}` | `super_admin` | 删除普通用户（禁止删除最后一个超管或自己） |
| `GET /api/admin/security` | `super_admin` | 获取密码策略、防爆破配置（`ip_max_failures`、`account_max_failures`、`window_minutes`、`lock_minutes`）及当前受限/失败的 IP 与账号列表 |
| `PUT /api/admin/security/policy` | `super_admin` | 更新动态密码复杂度策略与防爆破阈值 |
| `POST /api/admin/security/unlock` | `super_admin` | 一键解除指定或全部 IP/账号的防爆破锁定 |
| `GET /api/admin/audit-logs` | `super_admin` | 分页检索操作审计日志（支持 `q`、`action`、`status`、`start_time`、`end_time`、`page`、`page_size`；`q` 同时联动匹配 `audit_log_items` 中的批量文件名/路径，并在响应返回 `item_count`） |
| `GET /api/admin/audit-logs/export` | `super_admin` | 按相同筛选条件导出 UTF-8 BOM CSV 审计日志报表 |
| `GET /api/admin/audit-logs/{id}/items` | `super_admin` | 分页查看某条批量审计日志关联的完整文件/目录明细（支持 `q`、`page`、`page_size`） |
| `GET /api/admin/audit-logs/{id}/items/export` | `super_admin` | 导出某条批量审计日志的完整/筛选后文件与目录明细 UTF-8 BOM CSV |

---

## 6. 前端设计规范（Vuestic UI + 暖米纸护眼配色）

- **组件库**：`vuestic-ui`（固定 `56px` 顶栏与 `250px` 侧栏采用原生静态 CSS 壳层以消除初始化重排，配合 `VaNavbar`、`VaButton`、`VaButtonToggle`、`VaButtonGroup`、`VaBadge`、`VaChip`、`VaDataTable`、`VaModal`、`VaInput`、`VaSelect`、`VaPagination`）
- **暖米纸护眼色板（Warm Paper Theme）**：
  - `backgroundPrimary`（工作区底色）：`#F3F1EC`
  - `backgroundSecondary`（卡片/表格柔光表面）：`#FAF8F4`
  - `backgroundSidebar`（左侧导航栏底色）：`#EAE7E0`
  - `sidebarActiveBg`（侧栏选中高亮条）：`#D7E4F5`
  - `primary`（Vuestic 柔和钴蓝主按钮）：`#2C62D6`
  - `textPrimary`（深暖炭灰）：`#292824`
  - `textSecondary`（次要说明灰）：`#6B6860`
  - `success` / `warning` / `danger`：`#15803D` / `#D97706` / `#DC2626`
  - 支持右上角一键切换至柔和深色护眼主题（Dark Warm Slate）。
- **核心交互要求**：
  - 所有数字列（文件大小、速率、分片数、时间戳）启用 `font-variant-numeric: tabular-nums`。
  - 时间筛选区采用 `VaButtonToggle`（`全部` / `今天` / `近 7 天` / `近 30 天` / `自定义`）。
  - **网盘式极简文件列表、多级子目录树、悬浮操作与右键菜单**：`FileWorkspace` 采用极简列结构（`[复选框] | 文件名（含子文件夹行、悬浮快捷操作与校验微标） | 大小 | 类型（跨目录/递归搜索模式下附完整目录路径标签） | 上传时间`），消除宽表格横向溢出；支持目录内「新建子文件夹」、面包屑导航（`根目录 > 子目录`）、进入子目录、子目录重命名/移动/删除及与文件混合打包下载；面包屑栏常驻占位在文件列表卡片顶部（单行固定高度、不换行横向滚动、进出子目录时乐观即时更新且表头位置纹丝不动）；取消独立的「全部可见文件」左侧导航页，改为默认直达首个可见目录，并在存在多个可见目录且输入搜索关键字时于搜索栏动态提供「当前目录 / 全部目录」范围切换开关；支持列头点击排序（文件名、大小、上传时间）及表头选中态提示（`已选中 N 个项`），顶部目录描述栏、面包屑栏、操作区、分页栏与表头采用固定高度占位（同时禁用表格行洗牌动画并启用 `scrollbar-gutter: stable` 与弹窗 `allow-body-scroll`）以消除切换目录、勾选或删除文件时的窗口抖动；悬停或选中行时在 `文件名` 列右侧浮现轻量操作图标（`下载`、`删除`、`··· 更多`宽松菜单，移动端保留可见入口），同时支持在文件或子目录行上右键弹出上下文菜单，通过「详细信息」弹窗展示完整 `SHA-256`（支持一键复制）、安全校验等级、上传者、所属目录路径与 MIME 类型；在 `AdminConsole` 用户权限矩阵中，所有 `public` 公开目录的下载权限默认勾选并设为不可更改状态。
  - **URL 状态同步与页面刷新保持**：`App` 将当前选中目录（`?folder=<id>&sub=<sub_id>`）与管理后台视图（`?view=admin-users|admin-folders|admin-storage|admin-security|admin-locks|admin-audit`）双向同步至浏览器 URL 并监听 `popstate`，刷新页面或使用浏览器前进/后退时自动恢复对应目录层级或管理视图（无指定目录或无权限时安全落回首个可见目录）。
  - **克制提示与统一弹窗交互**：全局通知统一采用顶部居中（`top-center`）非堆叠轻提示（新提示自动替换旧提示），仅用于错误/拦截告警及剪贴板复制、密码修改、GC 释放容量、防爆破解锁等无直观视觉变更的反馈，避免在列表/目录已即时更新的操作上弹出冗余提示；全站所有危险删除确认（文件、子目录、用户、目录）均使用应用内 `<va-modal>`（全局启用 `allow-body-scroll` 防抖动并关闭弹窗过渡动画 `withoutTransitions: true` 与轻量化阴影，确保瞬开瞬关零光影卡顿），禁止调用浏览器原生 `window.confirm` / `alert`。
  - **工作区拖拽与文件夹上传队列**：进入拥有上传权限的具体目录或子目录时启用自适应深浅主题的工作区 Drag & Drop 覆盖层提示，支持「上传文件」与「上传文件夹」（`webkitdirectory`）及拖拽文件夹树（`webkitGetAsEntry` 递归解析并携带 `relative_path`）；上传状态由全局常驻 `useUploadManager` 托管，实施文件级并发排队（最多 3 个文件并发）与单分片指数退避重试（最多 3 次），在 `FileWorkspace` 文件列表顶部以置顶行内嵌展示上传进度（`大小` 列显示 `已传 / 总大小`，行内呈现速率、剩余时间、进度条、百分比与暂停/续传/取消操作；同名文件自动重命名后同步显示最终文件名；断点续传静默衔接，不弹出冗余提示并隐藏底层分片计数），完结后原地无缝切换为正式文件行；`TopNavbar` 同步提供极简全局传输状态胶囊，点击可一键跳转至对应上传目录。
  - **顶部导航栏、账户菜单与登录弹窗规范**：`TopNavbar` 在 HTTPS 环境下隐藏冗余的加密状态徽标（仅在非安全 HTTP 明文模式下展示 `HTTP 明文模式` 提示）；账户下拉菜单采用宽松卡片式布局，具备垂直安全间距（`offset`）、顶部账号身份与角色信息区、分割线及充足的菜单项内边距（`修改密码` / `退出登录`），点击菜单项后自动收起菜单；`LoginModal` 修改密码弹窗与 `AdminConsole` 新建/重置密码弹窗均实时读取 `password_policy` 并逐条展示实时校验打勾状态；`LoginModal` 登录与改密错误提示固定放置于底部左侧按钮旁空位（固定行高 `min-height` 与最多两行截断），确保输入错误时弹窗高度零抖动。
  - **管理控制台单一导航与安全治理**：超级管理员的「用户与权限矩阵」「目录空间管理」「存储与分片治理」「安全策略」「锁定管理」「审计日志」统一由左侧 `SidebarNav`「管理控制台」分组直达切换（`锁定管理` 菜单支持显示实时锁定数提示徽标），`AdminConsole` 按需异步加载并直接渲染对应独立管理视图（不重复展示顶部的横幅与 Tab 切换条，避免多块堆叠拥挤与双层滚动）；其中 `安全策略` 采用上下卡片布局分别呈现密码复杂度与防爆破策略配置，`审计日志` 与 `锁定管理` 表格采用 `table-layout: fixed` 固定列宽、单行截断悬浮显示全文、固定高度容器及常驻占位分页栏（禁用行动画），确保切换筛选状态时列宽与页面高度零跳变；审计栏支持关键词、操作类型、结果状态与时间范围筛选及 CSV 导出，涉及批量或级联删除（`batch_delete`、`batch_move`、`batch_download`、`upload_batch`、`folder_delete`、`subfolder_delete`）且关联明细条目（`item_count > 0`）的审计行支持点击「清单 (N)」在弹窗中分页检索或导出完整文件/目录清单。

---

## 7. 容器化与自签名 HTTPS 方案

- `docker-compose.yml` 暴露可配置端口：`HTTPS_PORT`（默认 `8443`）与 `HTTP_PORT`（默认 `8088`）。
- `trans-gateway`（Caddy 2）：
  - 默认 `TRANS_TLS_MODE=self_signed`：使用 `tls internal` 自动为局域网 IP / 域名签发内网证书并代理至 `trans-app:8080`；
  - 支持 `TRANS_TLS_MODE=http` 纯 HTTP 模式与 `TRANS_TLS_MODE=custom` 外部证书挂载模式；
  - 流式透传大文件上传/下载请求，无小文件缓冲上限阻塞。
