# Trans 局域网安全文件传输系统 — 项目开发架构文档与 API 契约

> 版本：v1.0.0  
> 状态：已定稿（文档先行，前后端及容器配置须与本文档保持 100% 同步）

---

## 1. 系统定位与核心需求映射

Trans 是一个面向局域网的**多权限安全文件传输 Web 服务**，支持：
1. **便捷传输**：支持浏览器全区拖拽上传与文件选择上传，已上传文件随时提供高速下载及批量打包下载。
2. **传输与存储安全**：默认通过自签名 HTTPS（TLS）提供传输加密并解锁浏览器硬件加速 WebCrypto；后端实施会话认证、登录防爆破、UUID 物理隔离防路径穿越、`Content-Disposition: attachment` + `nosniff` 防 XSS、磁盘安全水位线熔断保护。
3. **RBAC + 目录级 ACL 权限模型**：
   - **未登录普通访客**：免登录访问，仅可见 `public` 公开目录，仅可浏览、筛选与下载。
   - **已登录普通用户**：除 `public` 目录外，仅可见并按超级管理员授予的目录权限位（`can_download` / `can_upload` / `can_delete`）操作对应授权目录。
   - **超级管理员（`super_admin`）**：拥有全部目录的完全控制权、用户与权限矩阵管理、目录创建/属性切换、系统存储治理及未完成分片清理。
4. **20 GB 单文件上限与断电续传**：
   - 基于同一持久化挂载卷内的 **`WriteAt` 偏移直写 + `fsync` + SQLite WAL（`synchronous=FULL`）分片状态表 + 原子 `rename`**。
   - 消除传统分片合并带来的 2 倍磁盘空间膨胀与合并阶段断电损坏风险；断电或容器重启后，已落盘分片全部保留，客户端重连/重新选择原文件即可秒级跳过已传分片继续传输；下载全面支持 HTTP `Range`（`206 Partial Content`）。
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
│       │   ├── users.go
│       │   ├── files.go
│       │   ├── uploads.go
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
│       ├── utils/format.ts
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
3. `folders`: `id`, `name` (UNIQUE), `description`, `visibility` (`public` | `private`), `created_by`, `created_at`, `updated_at`
4. `folder_permissions`: `(user_id, folder_id)` PK, `can_download`, `can_upload`, `can_delete`
5. `files`: `id` (UUID PK), `folder_id` (FK), `original_name`, `storage_key` (UNIQUE), `size_bytes`, `mime_type`, `sha256`, `integrity_status` (`verified_chunks` | `verified_full`), `uploaded_by`, `uploaded_by_name`, `created_at`
6. `upload_sessions`: `id` (UUID PK), `folder_id` (FK), `user_id` (FK), `original_name`, `size_bytes`, `chunk_size`, `total_chunks`, `file_fingerprint`, `temp_path`, `status` (`uploading` | `completing` | `completed` | `expired`), `created_at`, `updated_at`, `expires_at`
7. `upload_chunks`: `(upload_id, chunk_index)` PK, `size_bytes`, `sha256`, `created_at`

核心索引：
- `idx_files_folder_created ON files(folder_id, created_at DESC)`
- `idx_files_created ON files(created_at DESC)`
- `idx_files_name ON files(original_name COLLATE NOCASE)`
- `idx_upload_resume ON upload_sessions(user_id, folder_id, file_fingerprint, status)`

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
| `POST /api/auth/login` | 公开（含 IP 限流） | 请求 `{username, password}`；成功写 Cookie 并返回用户信息 |
| `POST /api/auth/logout` | 公开/已登录 | 销毁服务端会话并清除 Cookie |
| `GET /api/auth/me` | 公开 | 返回当前认证态：`{authenticated, user?}` |
| `PUT /api/auth/password` | 已登录 | 请求 `{old_password, new_password}`，修改当前账号密码 |

### 5.3 目录接口（`/api/folders`）
| 方法与路径 | 权限 | 说明 |
| :--- | :--- | :--- |
| `GET /api/folders` | 公开（按身份过滤） | 返回当前用户可见的目录列表，含当前用户对每个目录的有效权限 `{can_download, can_upload, can_delete}` 与文件计数/占用大小 |
| `POST /api/folders` | `super_admin` | 创建目录 `{name, description, visibility}` |
| `PATCH /api/folders/{id}` | `super_admin` | 修改目录名、描述或切换 `public`/`private` |
| `DELETE /api/folders/{id}` | `super_admin` | 删除空目录（或带 `?force=true` 级联删除目录及其所有文件与物理文件） |

### 5.4 文件查询、下载、整理与删除（`/api/files`）
| 方法与路径 | 权限 | 说明 |
| :--- | :--- | :--- |
| `GET /api/files` | 公开（SQL 层严格权限过滤） | 查询参数：`folder_id`（可选，不传则查全部可见目录）、`q`（文件名模糊匹配）、`start_time` / `end_time`（Unix 秒）、`sort_by`（`created_at` \| `size_bytes` \| `original_name`）、`order`（`desc` \| `asc`）、`page`（默认 1）、`page_size`（默认 20，最大 100） |
| `GET /api/files/{id}/download` | 对应目录 `can_download` | 支持 HTTP `Range` / `206 Partial Content`；响应头固定 `Content-Disposition: attachment` 与 `X-Content-Type-Options: nosniff` |
| `POST /api/files/batch-download` | 对应所有文件 `can_download` | 请求 `{file_ids: string[]}`（或表单提交以支持浏览器原生保存），流式打包未压缩 ZIP 输出 |
| `PATCH /api/files/{id}` | 源目录 `can_delete`（移动还需目标目录 `can_upload`） | 重命名或移动单个文件 `{original_name?, folder_id?}`；仅更新数据库元数据与 MIME 类型，物理 UUID 文件零拷贝；返回更新后的文件详情 |
| `POST /api/files/batch-move` | 所有源文件 `can_delete` + 目标目录 `can_upload` | 请求 `{file_ids: string[], target_folder_id: number}`，事务校验权限后批量跨目录移动 |
| `DELETE /api/files/{id}` | 对应目录 `can_delete`（或 `super_admin`） | 删除数据库记录并移除物理文件 |
| `POST /api/files/batch-delete` | 对应所有文件 `can_delete`（或 `super_admin`） | 请求 `{file_ids: string[]}`，事务校验权限后批量删除 |

### 5.5 断点续传接口（`/api/uploads`）
| 方法与路径 | 权限 | 说明 |
| :--- | :--- | :--- |
| `GET /api/uploads/active` | 已登录（仅返回本人未完成任务，超管可传 `?all=true`） | 返回状态为 `uploading` 的任务及其已传分片数、进度，用于刷新/断电重启后引导恢复 |
| `POST /api/uploads/init` | 对应目录 `can_upload` | 请求 `{folder_id, original_name, size_bytes, file_fingerprint}`；返回 `{upload_id, chunk_size, total_chunks, uploaded_chunks: number[], resumed: boolean}` |
| `GET /api/uploads/{id}` | 任务所有者或超管 | 查询某任务的最新 `uploaded_chunks` 状态 |
| `PUT /api/uploads/{id}/chunks/{index}` | 任务所有者 | 请求头含 `X-Chunk-SHA256`，请求体为原始二进制分片；服务端校验哈希 + `WriteAt` + `fsync` + 入库 |
| `POST /api/uploads/{id}/complete` | 任务所有者 | 校验全部分片到齐，执行原子 `rename` 与入库，返回完整文件元数据 |
| `DELETE /api/uploads/{id}` | 任务所有者或超管 | 取消上传并清理临时文件与分片记录 |

### 5.6 用户权限与系统治理（`/api/admin` & `/api/system`）
| 方法与路径 | 权限 | 说明 |
| :--- | :--- | :--- |
| `GET /api/system/health` | 公开 | 服务健康检查 `{status: "ok", https_mode, max_file_size_bytes, chunk_size_bytes}` |
| `GET /api/admin/storage` | `super_admin` | 磁盘总容量、已用、可用、安全保留阈值、正式文件占用、临时分片占用、未完成任务数 |
| `POST /api/admin/uploads/gc` | `super_admin` | 清理过期未完成分片（可选 `all_stale=true` 强制清理全部超期任务） |
| `GET /api/admin/users` | `super_admin` | 用户列表（含各自目录权限矩阵） |
| `POST /api/admin/users` | `super_admin` | 创建普通用户 `{username, password, is_active, permissions: [{folder_id, can_download, can_upload, can_delete}]}` |
| `PATCH /api/admin/users/{id}` | `super_admin` | 更新用户状态、重置密码或全量更新其目录权限矩阵 |
| `DELETE /api/admin/users/{id}` | `super_admin` | 删除普通用户（禁止删除最后一个超管或自己） |

---

## 6. 前端设计规范（Vuestic UI + 暖米纸护眼配色）

- **组件库**：`vuestic-ui`（使用 `VaLayout`、`VaNavbar`、`VaSidebar`、`VaButton`、`VaButtonToggle`、`VaButtonGroup`、`VaBadge`、`VaChip`、`VaDataTable`、`VaModal`、`VaInput`、`VaSelect`、`VaPagination`）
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
  - **网盘式极简文件列表、悬浮操作与右键菜单**：`FileWorkspace` 采用极简列结构（`[复选框] | 文件名（含悬浮快捷操作与校验微标） | 大小 | 类型（跨目录搜索模式下附目录标签） | 上传时间`），消除宽表格横向溢出；取消独立的「全部可见文件」左侧导航页，改为默认直达首个可见目录，并在存在多个可见目录且输入搜索关键字时于搜索栏动态提供「当前目录 / 全部目录」范围切换开关；支持列头点击排序（文件名、大小、上传时间）及表头选中态提示（`已选中 N 个文件`），顶部目录描述栏、操作区、分页栏与表头采用固定高度占位（同时禁用表格行洗牌动画并启用 `scrollbar-gutter: stable` 与弹窗 `allow-body-scroll`）以消除切换目录、勾选或删除文件时的窗口抖动；悬停或选中行时在 `文件名` 列右侧浮现轻量操作图标（`下载`、`删除`、`··· 更多`宽松菜单，移动端保留可见入口），同时支持在文件行上右键弹出上下文菜单（`下载`、`移动到`、`重命名`、`详细信息`、`复制文件名`、`复制 SHA-256`、`删除`，多选态下提供批量下载/移动/删除快捷项，上传任务行提供暂停/继续/续传/取消），通过「详细信息」弹窗展示完整 `SHA-256`（支持一键复制）、安全校验等级、上传者、所属目录与 MIME 类型；在 `AdminConsole` 用户权限矩阵中，所有 `public` 公开目录的下载权限默认勾选并设为不可更改状态。
  - **URL 状态同步与页面刷新保持**：`App` 将当前选中目录（`?folder=<id>`）与管理后台视图（`?view=admin-users|admin-folders|admin-storage`）双向同步至浏览器 URL 并监听 `popstate`，刷新页面或使用浏览器前进/后退时自动恢复对应目录或管理视图（无指定目录或无权限时安全落回首个可见目录）。
  - **克制提示与统一弹窗交互**：全局通知统一采用顶部居中（`top-center`）非堆叠轻提示（新提示自动替换旧提示），仅用于错误/拦截告警及剪贴板复制、密码修改、GC 释放容量等无直观视觉变更的反馈，避免在列表/目录已即时更新的操作上弹出冗余提示；全站所有危险删除确认（文件、用户、目录）均使用应用内 `<va-modal>`（启用 `allow-body-scroll` 防抖动），禁止调用浏览器原生 `window.confirm` / `alert`。
  - **工作区拖拽与行内上传进度**：进入拥有上传权限的具体目录时启用工作区 Drag & Drop 覆盖层提示与拖拽上传；上传状态由全局常驻 `useUploadManager` 托管，在 `FileWorkspace` 文件列表顶部以置顶行内嵌展示上传进度（`大小` 列显示 `已传 / 总大小`，行内呈现速率、剩余时间、进度条、百分比与暂停/续传/取消操作；断点续传静默衔接，不弹出冗余提示并隐藏底层分片计数），完结后原地无缝切换为正式文件行；`TopNavbar` 同步提供极简全局传输状态胶囊，点击可一键跳转至对应上传目录。

---

## 7. 容器化与自签名 HTTPS 方案

- `docker-compose.yml` 暴露可配置端口：`HTTPS_PORT`（默认 `8443`）与 `HTTP_PORT`（默认 `8088`）。
- `trans-gateway`（Caddy 2）：
  - 默认 `TRANS_TLS_MODE=self_signed`：使用 `tls internal` 自动为局域网 IP / 域名签发内网证书并代理至 `trans-app:8080`；
  - 支持 `TRANS_TLS_MODE=http` 纯 HTTP 模式与 `TRANS_TLS_MODE=custom` 外部证书挂载模式；
  - 流式透传大文件上传/下载请求，无小文件缓冲上限阻塞。
