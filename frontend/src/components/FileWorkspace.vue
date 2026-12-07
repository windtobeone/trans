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
      <div class="trans-workspace-header-row">
        <div class="trans-workspace-header-left">
          <div class="trans-workspace-title-row">
            <h2 style="margin: 0; font-size: 18px; font-weight: 700; line-height: 24px; white-space: nowrap;">
              {{ currentFolder ? currentFolder.name : '暂无可用目录' }}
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
          <p class="trans-workspace-desc">
            {{
              isCrossFolderSearch
                ? `正在跨全部可见目录检索「${searchQuery.trim()}」`
                : currentFolder
                  ? (currentFolder.description || '暂无目录说明')
                  : '请先创建或联系管理员分配目录权限'
            }}
          </p>
        </div>

        <!-- Primary Upload & Batch Actions -->
        <div class="trans-workspace-actions">
          <va-button-group v-if="selectedFiles.length > 0" preset="secondary">
            <va-button color="primary" size="small" @click="batchDownload">
              <Download :size="14" style="margin-right: 5px;" /> 打包下载 ({{ selectedFiles.length }})
            </va-button>
            <va-button
              v-if="canBatchMove"
              color="primary"
              size="small"
              @click="openMoveModal(selectedFiles)"
            >
              <FolderInput :size="14" style="margin-right: 5px;" /> 移动到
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

          <va-button
            v-if="currentFolder?.permissions.can_upload"
            color="primary"
            @click="triggerFilePicker(currentFolder.id)"
          >
            <Upload :size="15" style="margin-right: 6px;" /> 上传文件
          </va-button>
        </div>
      </div>

      <!-- Search + Optional Cross-Folder Scope Toggle + ButtonToggle Time Filter -->
      <div style="display: flex; align-items: center; justify-content: space-between; gap: 12px; flex-wrap: wrap;">
        <div style="display: flex; align-items: center; gap: 10px; flex-wrap: wrap; max-width: 100%;">
          <va-input
            v-model="searchQuery"
            placeholder="模糊搜索文件名..."
            clearable
            style="width: 280px; max-width: 100%;"
          >
            <template #prependInner>
              <Search :size="15" style="color: var(--trans-text-secondary);" />
            </template>
          </va-input>

          <va-button-toggle
            v-if="showScopeToggle"
            v-model="searchScope"
            :options="searchScopeOptions"
            color="primary"
            preset="secondary"
            size="small"
            border-color="primary"
          />
        </div>

        <va-button-toggle
          v-model="timePreset"
          :options="timePresetOptions"
          color="primary"
          preset="secondary"
          size="small"
          border-color="primary"
        />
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

    <!-- Netdisk-style File List Card -->
    <va-card class="trans-card" style="padding: 8px 16px 16px; flex: 1; overflow-x: auto;">
      <va-data-table
        v-model="tableSelection"
        :items="tableItems"
        :columns="columns"
        :loading="loading"
        :animated="false"
        :row-bind="rowBind"
        selectable
        select-mode="multiple"
        items-track-by="id"
        no-data-html="<div style='padding:36px;color:var(--trans-text-secondary);'>暂无符合条件的文件</div>"
        @row:contextmenu="onRowContextMenu"
      >
        <!-- Header Slots: Column Sorting & Selection Summary -->
        <template #header(original_name)>
          <div class="trans-th-slot">
            <button type="button" class="trans-sort-header" @click="toggleSort('original_name')">
              <span>文件名</span>
              <ArrowUp v-if="sortBy === 'original_name' && sortOrder === 'asc'" :size="13" class="trans-sort-active" />
              <ArrowDown v-else-if="sortBy === 'original_name' && sortOrder === 'desc'" :size="13" class="trans-sort-active" />
              <ArrowUpDown v-else :size="13" class="trans-sort-idle" />
            </button>
            <span v-if="selectedFiles.length > 0" class="trans-selection-pill">
              已选中 {{ selectedFiles.length }} 个文件
            </span>
          </div>
        </template>

        <template #header(size_bytes)>
          <div class="trans-th-slot">
            <button type="button" class="trans-sort-header" @click="toggleSort('size_bytes')">
              <span>大小</span>
              <ArrowUp v-if="sortBy === 'size_bytes' && sortOrder === 'asc'" :size="13" class="trans-sort-active" />
              <ArrowDown v-else-if="sortBy === 'size_bytes' && sortOrder === 'desc'" :size="13" class="trans-sort-active" />
              <ArrowUpDown v-else :size="13" class="trans-sort-idle" />
            </button>
          </div>
        </template>

        <template #header(file_type)>
          <div class="trans-th-slot">
            <span>{{ isCrossFolderSearch ? '类型 · 目录' : '类型' }}</span>
          </div>
        </template>

        <template #header(created_at)>
          <div class="trans-th-slot">
            <button type="button" class="trans-sort-header" @click="toggleSort('created_at')">
              <span>上传时间</span>
              <ArrowUp v-if="sortBy === 'created_at' && sortOrder === 'asc'" :size="13" class="trans-sort-active" />
              <ArrowDown v-else-if="sortBy === 'created_at' && sortOrder === 'desc'" :size="13" class="trans-sort-active" />
              <ArrowUpDown v-else :size="13" class="trans-sort-idle" />
            </button>
          </div>
        </template>

        <!-- File Name + Inline Hover Actions -->
        <template #cell(original_name)="{ rowData }">
          <div class="trans-name-cell">
            <div class="trans-name-main">
              <UploadCloud
                v-if="rowData.row_kind === 'upload'"
                :size="17"
                style="color: var(--trans-primary); flex-shrink: 0;"
              />
              <FileArchive v-else-if="isArchive(rowData.original_name)" :size="17" style="color: var(--trans-warning); flex-shrink: 0;" />
              <FileText v-else :size="17" style="color: var(--trans-primary); flex-shrink: 0;" />

              <span class="trans-file-name" :title="rowData.original_name">
                {{ rowData.original_name }}
              </span>

              <span
                v-if="rowData.row_kind === 'file'"
                class="trans-integrity-icon"
                :title="`${rowData.integrity_status === 'verified_full' ? '完整 SHA-256 校验通过' : '分片 SHA-256 校验通过'}\nSHA-256: ${rowData.sha256}`"
              >
                <ShieldCheck :size="14" />
              </span>
            </div>

            <!-- Upload task inline controls -->
            <div v-if="rowData.row_kind === 'upload'" class="trans-upload-actions">
              <button
                v-if="rowData.task.status === 'uploading'"
                type="button"
                class="trans-icon-btn"
                title="暂停上传"
                @click.stop="pauseTask(rowData.task)"
              >
                <Pause :size="15" />
              </button>
              <button
                v-if="rowData.task.status === 'paused' || rowData.task.status === 'error'"
                type="button"
                class="trans-icon-btn trans-icon-btn--primary"
                title="继续上传"
                @click.stop="resumeLocalOrPick(rowData.task)"
              >
                <Play :size="15" />
              </button>
              <va-button
                v-if="rowData.task.status === 'interrupted'"
                size="small"
                color="warning"
                @click.stop="pickFileToResume(rowData.task)"
              >
                选择原文件续传
              </va-button>
              <button
                v-if="rowData.task.status !== 'completing'"
                type="button"
                class="trans-icon-btn trans-icon-btn--danger"
                title="取消并清理临时分片"
                @click.stop="cancelTask(rowData.task)"
              >
                <X :size="15" />
              </button>
            </div>

            <!-- Formal file hover/selected quick actions -->
            <div
              v-else
              class="trans-row-actions"
              :class="{ 'trans-row-actions--open': activeMenuId === rowData.id }"
            >
              <a
                v-if="rowData.can_download"
                :href="api.downloadUrl(rowData.id)"
                class="trans-icon-btn"
                title="下载文件（支持断点续传）"
                @click.stop
              >
                <Download :size="15" />
              </a>
              <button
                v-if="rowData.can_delete"
                type="button"
                class="trans-icon-btn trans-icon-btn--danger"
                title="删除文件"
                @click.stop="confirmSingleDelete(rowData)"
              >
                <Trash2 :size="15" />
              </button>
              <va-dropdown
                placement="bottom-end"
                :model-value="activeMenuId === rowData.id"
                @update:model-value="(open: boolean) => (activeMenuId = open ? rowData.id : null)"
              >
                <template #anchor>
                  <button
                    type="button"
                    class="trans-icon-btn"
                    title="更多操作"
                    @click.stop
                  >
                    <MoreHorizontal :size="16" />
                  </button>
                </template>
                <va-dropdown-content class="trans-more-dropdown">
                  <button
                    v-if="canMoveFile(rowData)"
                    type="button"
                    class="trans-dropdown-item"
                    @click="activeMenuId = null; openMoveModal([rowData])"
                  >
                    移动到
                  </button>
                  <button
                    v-if="canRenameFile(rowData)"
                    type="button"
                    class="trans-dropdown-item"
                    @click="activeMenuId = null; openRenameModal(rowData)"
                  >
                    重命名
                  </button>
                  <button
                    type="button"
                    class="trans-dropdown-item"
                    @click="activeMenuId = null; openDetailModal(rowData)"
                  >
                    详细信息
                  </button>
                  <button
                    type="button"
                    class="trans-dropdown-item"
                    @click="activeMenuId = null; copyValue(rowData.original_name, '文件名')"
                  >
                    复制文件名
                  </button>
                  <button
                    type="button"
                    class="trans-dropdown-item"
                    @click="activeMenuId = null; copyValue(rowData.sha256, 'SHA-256 摘要')"
                  >
                    复制 SHA-256
                  </button>
                  <a
                    v-if="rowData.can_download"
                    :href="api.downloadUrl(rowData.id)"
                    class="trans-dropdown-item"
                    @click="activeMenuId = null"
                  >
                    下载
                  </a>
                  <button
                    v-if="rowData.can_delete"
                    type="button"
                    class="trans-dropdown-item trans-dropdown-item--danger"
                    @click="activeMenuId = null; confirmSingleDelete(rowData)"
                  >
                    删除
                  </button>
                </va-dropdown-content>
              </va-dropdown>
            </div>
          </div>
        </template>

        <!-- Size Column -->
        <template #cell(size_bytes)="{ rowData }">
          <span v-if="rowData.row_kind === 'upload'" class="tabular-nums" style="white-space: nowrap; font-size: 13px;">
            {{ formatBytes(rowData.uploaded_bytes) }} / {{ formatBytes(rowData.size_bytes) }}
          </span>
          <span v-else class="tabular-nums" style="white-space: nowrap; font-size: 13px;">
            {{ formatBytes(rowData.size_bytes) }}
          </span>
        </template>

        <!-- Type / Inline Progress Column -->
        <template #cell(file_type)="{ rowData }">
          <div v-if="rowData.row_kind === 'upload'" style="min-width: 160px; max-width: 210px;">
            <div
              class="tabular-nums"
              style="display: flex; align-items: center; justify-content: space-between; gap: 8px; font-size: 12px; margin-bottom: 4px;"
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
          <div v-else style="display: flex; align-items: center; gap: 6px; white-space: nowrap;">
            <span style="font-size: 13px; color: var(--trans-text-secondary);">
              {{ formatFileType(rowData.original_name) }}
            </span>
            <span
              v-if="isCrossFolderSearch"
              class="trans-folder-tag"
              :title="`所属目录：${rowData.folder_name}`"
            >
              {{ rowData.folder_name }}
            </span>
          </div>
        </template>

        <!-- Created At / Upload Percentage Column -->
        <template #cell(created_at)="{ rowData }">
          <span v-if="rowData.row_kind === 'upload'" class="tabular-nums" style="color: var(--trans-text-secondary); font-size: 12px; white-space: nowrap;">
            <template v-if="rowData.task.status === 'hashing'">准备中</template>
            <template v-else-if="rowData.task.status === 'completing'">校验落盘</template>
            <template v-else-if="rowData.task.status === 'error'">上传失败</template>
            <template v-else>{{ uploadPct(rowData.task) }}%</template>
          </span>
          <span v-else class="tabular-nums" style="color: var(--trans-text-secondary); font-size: 13px; white-space: nowrap;">
            {{ formatTime(rowData.created_at) }}
          </span>
        </template>
      </va-data-table>

      <!-- Pagination -->
      <div
        style="display: flex; justify-content: space-between; align-items: center; margin-top: 14px; min-height: 36px; flex-wrap: wrap; gap: 10px;"
      >
        <template v-if="total > 0">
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
        </template>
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

    <!-- File Details Modal -->
    <va-modal v-model="detailModalOpen" hide-default-actions allow-body-scroll size="small">
      <template v-if="detailTarget">
        <div style="display: flex; align-items: center; gap: 8px; margin-bottom: 14px;">
          <Info :size="18" style="color: var(--trans-primary);" />
          <h3 style="margin: 0; font-size: 17px; font-weight: 700;">文件详细信息</h3>
        </div>

        <div class="trans-detail-grid">
          <div class="trans-detail-label">文件名</div>
          <div class="trans-detail-value" style="font-weight: 600; word-break: break-all;">
            {{ detailTarget.original_name }}
          </div>

          <div class="trans-detail-label">所属目录</div>
          <div class="trans-detail-value">
            <va-chip size="small" :color="detailTarget.folder_visibility === 'public' ? 'success' : 'warning'" outline>
              {{ detailTarget.folder_name }}
            </va-chip>
          </div>

          <div class="trans-detail-label">文件大小</div>
          <div class="trans-detail-value tabular-nums">
            {{ formatBytes(detailTarget.size_bytes) }}（{{ detailTarget.size_bytes.toLocaleString() }} 字节）
          </div>

          <div class="trans-detail-label">文件类型</div>
          <div class="trans-detail-value">
            {{ formatFileType(detailTarget.original_name) }} · {{ detailTarget.mime_type || 'application/octet-stream' }}
          </div>

          <div class="trans-detail-label">上传者</div>
          <div class="trans-detail-value">{{ detailTarget.uploaded_by_name }}</div>

          <div class="trans-detail-label">上传时间</div>
          <div class="trans-detail-value tabular-nums">{{ formatTime(detailTarget.created_at) }}</div>

          <div class="trans-detail-label">安全校验</div>
          <div class="trans-detail-value">
            <va-chip size="small" color="success" outline>
              {{ detailTarget.integrity_status === 'verified_full' ? '完整校验' : '分片校验' }}
            </va-chip>
          </div>

          <div class="trans-detail-label">SHA-256</div>
          <div class="trans-detail-value">
            <div style="display: flex; align-items: center; gap: 6px;">
              <code class="trans-sha-code">{{ detailTarget.sha256 }}</code>
              <va-button
                preset="secondary"
                size="small"
                title="复制 SHA-256"
                @click="copyValue(detailTarget.sha256, 'SHA-256 摘要')"
              >
                <Copy :size="13" />
              </va-button>
            </div>
          </div>
        </div>

        <div style="display: flex; justify-content: flex-end; gap: 8px; margin-top: 18px;">
          <a
            v-if="detailTarget.can_download"
            :href="api.downloadUrl(detailTarget.id)"
            style="text-decoration: none;"
          >
            <va-button color="primary" size="small">
              <Download :size="14" style="margin-right: 4px;" /> 下载文件
            </va-button>
          </a>
          <va-button preset="secondary" size="small" @click="detailModalOpen = false">关闭</va-button>
        </div>
      </template>
    </va-modal>

    <!-- Rename Modal -->
    <va-modal v-model="renameModalOpen" hide-default-actions allow-body-scroll size="small">
      <div style="display: flex; align-items: center; gap: 8px; margin-bottom: 12px;">
        <Pencil :size="17" style="color: var(--trans-primary);" />
        <h3 style="margin: 0; font-size: 17px; font-weight: 700;">重命名文件</h3>
      </div>
      <p style="margin: 0 0 10px; font-size: 12px; color: var(--trans-text-secondary);">
        仅修改文件名与类型识别，不会拷贝或改动磁盘上的物理文件。
      </p>
      <input
        ref="renameInputRef"
        v-model="renameInput"
        type="text"
        class="trans-rename-input"
        placeholder="输入新的文件名（含扩展名）"
        @keydown.enter.prevent="executeRename"
      />
      <div style="display: flex; justify-content: flex-end; gap: 8px; margin-top: 16px;">
        <va-button preset="secondary" @click="renameModalOpen = false">取消</va-button>
        <va-button color="primary" :loading="renaming" @click="executeRename">确认重命名</va-button>
      </div>
    </va-modal>

    <!-- Move File(s) Modal -->
    <va-modal v-model="moveModalOpen" hide-default-actions allow-body-scroll size="small">
      <div style="display: flex; align-items: center; gap: 8px; margin-bottom: 10px;">
        <FolderInput :size="17" style="color: var(--trans-primary);" />
        <h3 style="margin: 0; font-size: 17px; font-weight: 700;">
          {{ moveTargets.length > 1 ? `批量移动 ${moveTargets.length} 个文件` : '移动文件' }}
        </h3>
      </div>
      <p style="margin: 0 0 12px; font-size: 12px; color: var(--trans-text-secondary); word-break: break-all;">
        {{ moveTargets.length === 1 ? `将「${moveTargets[0].original_name}」移动到：` : '选择目标目录（仅展示您拥有上传权限的目录）：' }}
      </p>
      <div style="display: flex; flex-direction: column; gap: 6px; max-height: 240px; overflow-y: auto;">
        <button
          v-for="uf in uploadableFolders"
          :key="uf.id"
          type="button"
          class="trans-move-folder-item"
          :class="{
            'trans-move-folder-item--active': moveTargetFolderId === uf.id,
            'trans-move-folder-item--disabled': isSameFolderForAllTargets(uf.id),
          }"
          :disabled="isSameFolderForAllTargets(uf.id)"
          @click="moveTargetFolderId = uf.id"
        >
          <div style="display: flex; align-items: center; gap: 8px;">
            <FolderInput :size="15" />
            <span style="font-weight: 600;">{{ uf.name }}</span>
          </div>
          <span style="font-size: 11px; color: var(--trans-text-secondary);">
            {{ isSameFolderForAllTargets(uf.id) ? '当前所在目录' : (uf.visibility === 'public' ? '公开' : '私有') }}
          </span>
        </button>
      </div>
      <div style="display: flex; justify-content: flex-end; gap: 8px; margin-top: 16px;">
        <va-button preset="secondary" @click="moveModalOpen = false">取消</va-button>
        <va-button
          color="primary"
          :loading="moving"
          :disabled="moveTargetFolderId == null"
          @click="executeMove"
        >
          确认移动
        </va-button>
      </div>
    </va-modal>

    <!-- Delete confirmation modal -->
    <va-modal v-model="deleteModalOpen" hide-default-actions allow-body-scroll size="small">
      <h3 style="margin: 0 0 8px; font-size: 17px;">确认删除文件？</h3>
      <p style="margin: 0 0 18px; font-size: 13px; color: var(--trans-text-secondary);">
        {{ deleteTargetLabel }} 删除后物理文件将被立即清理且不可恢复。
      </p>
      <div style="display: flex; justify-content: flex-end; gap: 8px;">
        <va-button preset="secondary" @click="deleteModalOpen = false">取消</va-button>
        <va-button color="danger" :loading="deleting" @click="executeDelete">确认删除</va-button>
      </div>
    </va-modal>

    <!-- Row Right-Click Context Menu -->
    <Teleport to="body">
      <div
        v-if="contextMenu.visible && contextMenu.row"
        class="trans-context-menu"
        :style="{ left: `${contextMenu.x}px`, top: `${contextMenu.y}px` }"
        @pointerdown.stop
        @contextmenu.prevent
      >
        <template v-if="contextMenu.row.row_kind === 'file'">
          <a
            v-if="contextMenu.row.can_download"
            :href="api.downloadUrl(contextMenu.row.id)"
            class="trans-context-item"
            @click="closeContextMenu()"
          >
            <Download :size="15" />
            <span>下载</span>
          </a>
          <button
            v-if="canMoveFile(contextMenu.row)"
            type="button"
            class="trans-context-item"
            @click="runContextAction(() => openMoveModal([contextMenu.row as FormalRow]))"
          >
            <FolderInput :size="15" />
            <span>移动到</span>
          </button>
          <button
            v-if="canRenameFile(contextMenu.row)"
            type="button"
            class="trans-context-item"
            @click="runContextAction(() => openRenameModal(contextMenu.row as FormalRow))"
          >
            <Pencil :size="15" />
            <span>重命名</span>
          </button>
          <button
            type="button"
            class="trans-context-item"
            @click="runContextAction(() => openDetailModal(contextMenu.row as FormalRow))"
          >
            <Info :size="15" />
            <span>详细信息</span>
          </button>
          <button
            type="button"
            class="trans-context-item"
            @click="runContextAction(() => copyValue(contextMenu.row!.original_name, '文件名'))"
          >
            <Copy :size="15" />
            <span>复制文件名</span>
          </button>
          <button
            type="button"
            class="trans-context-item"
            @click="runContextAction(() => copyValue((contextMenu.row as FormalRow).sha256, 'SHA-256 摘要'))"
          >
            <ShieldCheck :size="15" />
            <span>复制 SHA-256</span>
          </button>

          <template v-if="selectedFiles.length > 1 && selectedIdSet.has(contextMenu.row.id)">
            <div class="trans-context-divider" />
            <button
              type="button"
              class="trans-context-item"
              @click="runContextAction(() => batchDownload())"
            >
              <Download :size="15" />
              <span>打包下载已选 ({{ selectedFiles.length }})</span>
            </button>
            <button
              v-if="canBatchMove"
              type="button"
              class="trans-context-item"
              @click="runContextAction(() => openMoveModal(selectedFiles))"
            >
              <FolderInput :size="15" />
              <span>批量移动到 ({{ selectedFiles.length }})</span>
            </button>
            <button
              v-if="canBatchDelete"
              type="button"
              class="trans-context-item trans-context-item--danger"
              @click="runContextAction(() => confirmBatchDelete())"
            >
              <Trash2 :size="15" />
              <span>批量删除 ({{ selectedFiles.length }})</span>
            </button>
          </template>
          <template v-else-if="contextMenu.row.can_delete">
            <div class="trans-context-divider" />
            <button
              type="button"
              class="trans-context-item trans-context-item--danger"
              @click="runContextAction(() => confirmSingleDelete(contextMenu.row as FormalRow))"
            >
              <Trash2 :size="15" />
              <span>删除</span>
            </button>
          </template>
        </template>

        <template v-else>
          <button
            v-if="contextMenu.row.task.status === 'uploading'"
            type="button"
            class="trans-context-item"
            @click="runContextAction(() => pauseTask((contextMenu.row as UploadRow).task))"
          >
            <Pause :size="15" />
            <span>暂停上传</span>
          </button>
          <button
            v-if="contextMenu.row.task.status === 'paused' || contextMenu.row.task.status === 'error'"
            type="button"
            class="trans-context-item"
            @click="runContextAction(() => resumeLocalOrPick((contextMenu.row as UploadRow).task))"
          >
            <Play :size="15" />
            <span>继续上传</span>
          </button>
          <button
            v-if="contextMenu.row.task.status === 'interrupted'"
            type="button"
            class="trans-context-item"
            @click="runContextAction(() => pickFileToResume((contextMenu.row as UploadRow).task))"
          >
            <Upload :size="15" />
            <span>选择原文件续传</span>
          </button>
          <button
            v-if="contextMenu.row.task.status !== 'completing'"
            type="button"
            class="trans-context-item trans-context-item--danger"
            @click="runContextAction(() => cancelTask((contextMenu.row as UploadRow).task))"
          >
            <X :size="15" />
            <span>取消上传</span>
          </button>
        </template>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  UploadCloud,
  Upload,
  Download,
  Trash2,
  Search,
  ArrowUpDown,
  ArrowUp,
  ArrowDown,
  FileText,
  FileArchive,
  ShieldCheck,
  MoreHorizontal,
  Info,
  Copy,
  Pencil,
  FolderInput,
  Pause,
  Play,
  X,
} from 'lucide-vue-next'
import { api, type FileView, type FolderView } from '../api/client'
import { useUploadManager, type UploadTask, type UploadTaskStatus } from '../composables/useUploadManager'
import { formatBytes, formatDuration, formatFileType, formatSpeed, formatTime } from '../utils/format'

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
const searchScope = ref<'folder' | 'all'>('folder')
const timePreset = ref<'all' | 'today' | '7d' | '30d' | 'custom'>('all')
const customStart = ref('')
const customEnd = ref('')
const sortBy = ref<'created_at' | 'size_bytes' | 'original_name'>('created_at')
const sortOrder = ref<'desc' | 'asc'>('desc')

const selectedIds = ref<string[]>([])
const activeMenuId = ref<string | null>(null)
const fileInputRef = ref<HTMLInputElement | null>(null)
const pendingTargetFolderId = ref<number | null>(null)
const resumeInputRef = ref<HTMLInputElement | null>(null)
const pendingResumeTask = ref<UploadTask | null>(null)

const detailModalOpen = ref(false)
const detailTarget = ref<FileView | null>(null)

const renameModalOpen = ref(false)
const renaming = ref(false)
const renameTarget = ref<FileView | null>(null)
const renameInput = ref('')
const renameInputRef = ref<HTMLInputElement | null>(null)

const moveModalOpen = ref(false)
const moving = ref(false)
const moveTargets = ref<FileView[]>([])
const moveTargetFolderId = ref<number | null>(null)

const contextMenu = ref<{
  visible: boolean
  x: number
  y: number
  row: WorkspaceRow | null
}>({
  visible: false,
  x: 0,
  y: 0,
  row: null,
})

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
      if (!isCrossFolderSearch.value && props.selectedFolderId !== null && t.folderId !== props.selectedFolderId) {
        return false
      }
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

const selectedIdSet = computed(() => new Set(selectedIds.value))

const selectedFiles = computed<FileView[]>(() =>
  files.value.filter((f) => selectedIdSet.value.has(f.id)),
)

const tableSelection = computed<(string | WorkspaceRow)[]>({
  get: () => selectedIds.value,
  set: (keys: (string | WorkspaceRow)[]) => {
    const formalIdSet = new Set(files.value.map((f) => f.id))
    const uploadIdSet = new Set(visibleUploadRows.value.map((u) => u.id))
    const normalizedKeys = keys
      .map((k) => (typeof k === 'string' ? k : k?.id))
      .filter((id): id is string => typeof id === 'string')

    const hasUploadKey = normalizedKeys.some((id) => uploadIdSet.has(id))
    const allFormalCurrentlySelected =
      files.value.length > 0 && files.value.every((f) => selectedIdSet.value.has(f.id))

    // Header "Select All" includes hidden upload row IDs; toggle all formal rows off when already all selected.
    if (hasUploadKey && allFormalCurrentlySelected) {
      selectedIds.value = []
      return
    }
    selectedIds.value = Array.from(new Set(normalizedKeys.filter((id) => formalIdSet.has(id))))
  },
})

function rowBind(item: Record<string, any>): Record<string, string> {
  const isContext = contextMenu.value.visible && contextMenu.value.row?.id === item.id
  if (item.row_kind === 'upload') {
    return { class: isContext ? 'trans-upload-row trans-row-context' : 'trans-upload-row' }
  }
  const classes = ['trans-file-row']
  if (selectedIdSet.value.has(item.id)) classes.push('trans-row-selected')
  if (isContext) classes.push('trans-row-context')
  return { class: classes.join(' ') }
}

function onRowContextMenu(payload: { event: MouseEvent; item: Record<string, any> }) {
  payload.event.preventDefault()
  activeMenuId.value = null
  const matched = tableItems.value.find((r) => r.id === payload.item.id)
  if (!matched) return

  const menuWidth = 198
  const menuHeight = matched.row_kind === 'file' ? 300 : 120
  const x = Math.max(8, Math.min(payload.event.clientX, window.innerWidth - menuWidth - 12))
  const y = Math.max(8, Math.min(payload.event.clientY, window.innerHeight - menuHeight - 12))
  contextMenu.value = { visible: true, x, y, row: matched }
}

function closeContextMenu() {
  if (contextMenu.value.visible) {
    contextMenu.value.visible = false
    contextMenu.value.row = null
  }
}

function runContextAction(fn: () => void) {
  fn()
  closeContextMenu()
}

function onGlobalKeydown(ev: KeyboardEvent) {
  if (ev.key === 'Escape') {
    closeContextMenu()
  }
}

function toggleSort(field: 'created_at' | 'size_bytes' | 'original_name') {
  if (sortBy.value === field) {
    sortOrder.value = sortOrder.value === 'desc' ? 'asc' : 'desc'
  } else {
    sortBy.value = field
    sortOrder.value = field === 'original_name' ? 'asc' : 'desc'
  }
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

function openDetailModal(f: FileView) {
  detailTarget.value = f
  detailModalOpen.value = true
}

function canRenameFile(f: FileView): boolean {
  return f.can_delete
}

function canMoveFile(f: FileView): boolean {
  return f.can_delete && uploadableFolders.value.some((uf) => uf.id !== f.folder_id)
}

function isSameFolderForAllTargets(folderId: number): boolean {
  return moveTargets.value.length > 0 && moveTargets.value.every((f) => f.folder_id === folderId)
}

function openRenameModal(f: FileView) {
  renameTarget.value = f
  renameInput.value = f.original_name
  renameModalOpen.value = true
  void nextTick(() => {
    const el = renameInputRef.value
    if (!el) return
    el.focus()
    const dotIdx = f.original_name.lastIndexOf('.')
    el.setSelectionRange(0, dotIdx > 0 ? dotIdx : f.original_name.length)
  })
}

async function executeRename() {
  if (!renameTarget.value || renaming.value) return
  const trimmed = renameInput.value.trim()
  if (!trimmed) {
    emit('notify', '文件名不能为空', 'warning')
    return
  }
  if (/[/\\]/.test(trimmed)) {
    emit('notify', '文件名不能包含路径分隔符 / 或 \\', 'warning')
    return
  }
  if (trimmed === renameTarget.value.original_name) {
    renameModalOpen.value = false
    return
  }
  renaming.value = true
  try {
    await api.updateFile(renameTarget.value.id, { original_name: trimmed })
    renameModalOpen.value = false
    await loadFiles(page.value, true)
  } catch (err: any) {
    emit('notify', err?.message || '重命名失败', 'danger')
  } finally {
    renaming.value = false
  }
}

function openMoveModal(targets: FileView[]) {
  if (targets.length === 0) return
  moveTargets.value = targets
  const firstDest = uploadableFolders.value.find((uf) => !targets.every((f) => f.folder_id === uf.id))
  moveTargetFolderId.value = firstDest?.id ?? null
  moveModalOpen.value = true
}

async function executeMove() {
  if (moveTargets.value.length === 0 || moveTargetFolderId.value == null || moving.value) return
  const targetId = moveTargetFolderId.value
  moving.value = true
  try {
    if (moveTargets.value.length === 1) {
      await api.updateFile(moveTargets.value[0].id, { folder_id: targetId })
    } else {
      await api.batchMoveFiles(
        moveTargets.value.map((f) => f.id),
        targetId,
      )
    }
    moveModalOpen.value = false
    emit('refresh-folders')
    await loadFiles(page.value, true)
  } catch (err: any) {
    emit('notify', err?.message || '移动失败', 'danger')
  } finally {
    moving.value = false
  }
}

async function copyValue(value: string, label: string) {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(value)
    } else {
      const ta = document.createElement('textarea')
      ta.value = value
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      document.body.appendChild(ta)
      ta.select()
      document.execCommand('copy')
      document.body.removeChild(ta)
    }
    emit('notify', `已复制${label}`, 'success')
  } catch {
    emit('notify', `复制${label}失败`, 'warning')
  }
}

const dragCounter = ref(0)
const dragActive = computed(() => props.selectedFolderId !== null && dragCounter.value > 0)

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

const searchScopeOptions = [
  { label: '当前目录', value: 'folder' },
  { label: '全部目录', value: 'all' },
]

const hasSearchQuery = computed(() => searchQuery.value.trim().length > 0)
const showScopeToggle = computed(() => hasSearchQuery.value && props.folders.length > 1)
const isCrossFolderSearch = computed(() => showScopeToggle.value && searchScope.value === 'all')

const columns = [
  { key: 'original_name', label: '文件名' },
  { key: 'size_bytes', label: '大小', width: '132px' },
  { key: 'file_type', label: '类型', width: '180px' },
  { key: 'created_at', label: '上传时间', width: '142px' },
]

const currentFolder = computed(() =>
  props.selectedFolderId == null ? null : props.folders.find((f) => f.id === props.selectedFolderId) || null,
)

const uploadableFolders = computed(() => props.folders.filter((f) => f.permissions.can_upload))

const uploadTargetFolder = computed(() =>
  props.selectedFolderId !== null && currentFolder.value?.permissions.can_upload ? currentFolder.value : null,
)

const canUploadTarget = computed(() => uploadTargetFolder.value !== null)

const canBatchDelete = computed(() =>
  selectedFiles.value.length > 0 && selectedFiles.value.every((f) => f.can_delete),
)

const canBatchMove = computed(
  () =>
    canBatchDelete.value &&
    uploadableFolders.value.some((uf) => !selectedFiles.value.every((f) => f.folder_id === uf.id)),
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

async function loadFiles(targetPage = page.value, silent = false) {
  if (!silent) {
    loading.value = true
  }
  page.value = targetPage
  try {
    const bounds = computeTimeBounds()
    const res = await api.listFiles({
      folder_id: isCrossFolderSearch.value ? null : props.selectedFolderId,
      q: searchQuery.value,
      start_time: bounds.start_time,
      end_time: bounds.end_time,
      sort_by: sortBy.value,
      order: sortOrder.value,
      page: page.value,
      page_size: pageSize.value,
    })
    if (res.items.length === 0 && targetPage > 1) {
      await loadFiles(targetPage - 1, silent)
      return
    }
    files.value = res.items
    total.value = res.total
    selectedIds.value = []
  } catch (err: any) {
    emit('notify', err?.message || '加载文件列表失败', 'danger')
  } finally {
    if (!silent) {
      loading.value = false
    }
  }
}

let searchTimer: number | undefined
watch(searchQuery, (val) => {
  if (!val.trim()) {
    searchScope.value = 'folder'
  }
  window.clearTimeout(searchTimer)
  searchTimer = window.setTimeout(() => void loadFiles(1), 280)
})

watch(searchScope, () => {
  if (hasSearchQuery.value) {
    void loadFiles(1)
  }
})

watch(() => props.selectedFolderId, () => {
  const scopeWillTriggerLoad = searchScope.value === 'all' && hasSearchQuery.value
  searchScope.value = 'folder'
  dragCounter.value = 0
  if (!scopeWillTriggerLoad && timePreset.value !== 'custom') {
    void loadFiles(1)
  }
})

watch([timePreset, sortBy, sortOrder, pageSize], () => {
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
  if (props.selectedFolderId === null) return
  if (!ev.dataTransfer?.types?.includes('Files')) return
  dragCounter.value++
}
function onDragOver(ev: DragEvent) {
  if (ev.dataTransfer) {
    ev.dataTransfer.dropEffect = props.selectedFolderId !== null && canUploadTarget.value ? 'copy' : 'none'
  }
}
function onDragLeave() {
  if (props.selectedFolderId === null) {
    dragCounter.value = 0
    return
  }
  dragCounter.value = Math.max(0, dragCounter.value - 1)
}
function onDrop(ev: DragEvent) {
  dragCounter.value = 0
  if (props.selectedFolderId === null) return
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
    emit('refresh-folders')
    await loadFiles(page.value, true)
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
  window.addEventListener('pointerdown', closeContextMenu)
  window.addEventListener('scroll', closeContextMenu, true)
  window.addEventListener('keydown', onGlobalKeydown)
  if (props.selectedFolderId != null) {
    void loadFiles(1)
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('pointerdown', closeContextMenu)
  window.removeEventListener('scroll', closeContextMenu, true)
  window.removeEventListener('keydown', onGlobalKeydown)
})

defineExpose({ loadFiles })
</script>

<style scoped>
.trans-workspace-header-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 12px;
  min-height: 52px;
  margin-bottom: 14px;
}

.trans-workspace-header-left {
  min-width: 0;
  flex: 1;
}

.trans-workspace-title-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 28px;
  flex-wrap: wrap;
}

.trans-workspace-desc {
  margin: 4px 0 0;
  font-size: 13px;
  line-height: 20px;
  height: 20px;
  color: var(--trans-text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.trans-workspace-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 36px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.trans-th-slot {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  height: 24px;
}

:deep(.va-data-table__table-th .trans-th-slot span) {
  flex-grow: 0;
}

.trans-date-input {
  padding: 5px 10px;
  border-radius: 6px;
  border: 1px solid var(--trans-border);
  background: var(--trans-bg-canvas);
  color: var(--trans-text-primary);
  font-size: 13px;
}

.trans-sort-header {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 0;
  border: none;
  background: transparent;
  color: inherit;
  font: inherit;
  font-weight: 600;
  cursor: pointer;
  user-select: none;
}

.trans-sort-header:hover {
  color: var(--trans-primary);
}

.trans-sort-idle {
  opacity: 0.4;
}

.trans-sort-active {
  color: var(--trans-primary);
}

.trans-selection-pill {
  font-size: 12px;
  font-weight: 600;
  line-height: 18px;
  height: 20px;
  display: inline-flex;
  align-items: center;
  flex: 0 0 auto;
  flex-grow: 0 !important;
  width: fit-content;
  color: var(--trans-primary);
  background: var(--trans-sidebar-active);
  padding: 1px 10px;
  border-radius: 999px;
  white-space: nowrap;
  flex-shrink: 0;
}

:deep(.va-data-table__table-td) {
  padding-top: 10px;
  padding-bottom: 10px;
  vertical-align: middle;
}

.trans-name-cell {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-width: 180px;
}

.trans-name-main {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  min-height: 28px;
  flex: 1;
}

.trans-file-name {
  font-size: 14px;
  font-weight: 500;
  line-height: 1.55;
  padding: 2px 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.trans-integrity-icon {
  display: inline-flex;
  align-items: center;
  color: var(--trans-success);
  opacity: 0.72;
  flex-shrink: 0;
}

.trans-row-actions,
.trans-upload-actions {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.trans-row-actions {
  opacity: 0;
  pointer-events: none;
  transition: opacity 0.12s ease;
}

:deep(.trans-file-row:hover) {
  background-color: var(--trans-sidebar-hover);
}

:deep(.trans-row-selected) {
  background-color: rgba(44, 98, 214, 0.06);
}

:deep(.trans-row-context) {
  background-color: rgba(44, 98, 214, 0.09);
}

.trans-context-menu {
  position: fixed;
  z-index: 2000;
  min-width: 186px;
  padding: 6px;
  border-radius: 10px;
  border: 1px solid var(--trans-border);
  background: var(--trans-bg-surface);
  box-shadow: 0 10px 28px rgba(41, 40, 36, 0.16);
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.trans-context-item {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  padding: 8px 12px;
  border: none;
  border-radius: 7px;
  background: transparent;
  color: var(--trans-text-primary);
  font-size: 13px;
  font-weight: 500;
  text-align: left;
  text-decoration: none;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.trans-context-item:hover {
  background-color: var(--trans-sidebar-hover);
  color: var(--trans-primary);
}

.trans-context-item--danger {
  color: var(--trans-danger);
}

.trans-context-item--danger:hover {
  background-color: rgba(220, 38, 38, 0.1);
  color: var(--trans-danger);
}

.trans-context-divider {
  height: 1px;
  margin: 4px 6px;
  background: var(--trans-border);
}

:deep(.trans-file-row:hover) .trans-row-actions,
:deep(.trans-file-row:focus-within) .trans-row-actions,
:deep(.trans-row-selected) .trans-row-actions,
.trans-row-actions--open {
  opacity: 1;
  pointer-events: auto;
}

@media (hover: none), (max-width: 768px) {
  .trans-row-actions {
    opacity: 1;
    pointer-events: auto;
  }
}

.trans-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 6px;
  border: none;
  background: transparent;
  color: var(--trans-text-secondary);
  cursor: pointer;
  text-decoration: none;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.trans-icon-btn:hover {
  background-color: rgba(44, 98, 214, 0.12);
  color: var(--trans-primary);
}

.trans-icon-btn--primary {
  color: var(--trans-primary);
}

.trans-icon-btn--danger:hover {
  background-color: rgba(220, 38, 38, 0.12);
  color: var(--trans-danger);
}

.trans-folder-tag {
  font-size: 11px;
  padding: 1px 6px;
  border-radius: 4px;
  border: 1px solid var(--trans-border);
  color: var(--trans-text-secondary);
  background: var(--trans-bg-canvas);
}

:deep(.trans-upload-row) {
  background-color: rgba(44, 98, 214, 0.04);
}

:deep(.trans-upload-row td:first-child .va-checkbox) {
  visibility: hidden;
  pointer-events: none;
}

.trans-detail-grid {
  display: grid;
  grid-template-columns: 76px 1fr;
  gap: 10px 12px;
  align-items: center;
  font-size: 13px;
}

.trans-detail-label {
  color: var(--trans-text-secondary);
  font-weight: 500;
}

.trans-detail-value {
  color: var(--trans-text-primary);
  min-width: 0;
}

.trans-sha-code {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 11px;
  padding: 4px 6px;
  border-radius: 6px;
  background: var(--trans-bg-canvas);
  border: 1px solid var(--trans-border);
  word-break: break-all;
  flex: 1;
}

.trans-rename-input {
  width: 100%;
  box-sizing: border-box;
  padding: 9px 12px;
  border-radius: 8px;
  border: 1px solid var(--trans-border);
  background: var(--trans-bg-canvas);
  color: var(--trans-text-primary);
  font-size: 14px;
  outline: none;
  transition: border-color 0.15s ease;
}

.trans-rename-input:focus {
  border-color: var(--trans-primary);
}

.trans-move-folder-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  width: 100%;
  padding: 10px 12px;
  border-radius: 8px;
  border: 1px solid var(--trans-border);
  background: var(--trans-bg-canvas);
  color: var(--trans-text-primary);
  font-size: 13px;
  cursor: pointer;
  transition: border-color 0.12s ease, background-color 0.12s ease;
}

.trans-move-folder-item:hover:not(:disabled) {
  border-color: var(--trans-primary);
  background: var(--trans-sidebar-hover);
}

.trans-move-folder-item--active {
  border-color: var(--trans-primary);
  background: var(--trans-sidebar-active);
  color: var(--trans-primary);
}

.trans-move-folder-item--disabled {
  opacity: 0.48;
  cursor: not-allowed;
}
</style>

<style>
.va-dropdown__content.trans-more-dropdown {
  min-width: 178px;
  padding: 6px 0 !important;
  border-radius: 10px !important;
  border: 1px solid var(--trans-border) !important;
  background: var(--trans-bg-surface) !important;
  box-shadow: 0 10px 28px rgba(41, 40, 36, 0.14) !important;
}

.trans-dropdown-item {
  display: block;
  width: 100%;
  box-sizing: border-box;
  padding: 10px 18px;
  border: none;
  background: transparent;
  color: var(--trans-text-primary);
  font-size: 14px;
  font-weight: 400;
  line-height: 1.4;
  text-align: left;
  text-decoration: none;
  cursor: pointer;
  transition: background-color 0.12s ease, color 0.12s ease;
}

.trans-dropdown-item:hover {
  background-color: var(--trans-sidebar-hover);
  color: var(--trans-primary);
}

.trans-dropdown-item--danger {
  color: var(--trans-danger);
}

.trans-dropdown-item--danger:hover {
  background-color: rgba(220, 38, 38, 0.08);
  color: var(--trans-danger);
}
</style>
