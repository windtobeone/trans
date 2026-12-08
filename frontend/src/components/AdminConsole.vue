<template>
  <div style="display: flex; flex-direction: column; gap: 16px;">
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

      <va-data-table
        :items="users"
        :columns="userColumns"
        :loading="loadingUsers"
        :animated="false"
        :no-data-html="(!usersLoaded || loadingUsers) ? '' : '暂无用户'"
      >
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
      <va-data-table
        :items="activeUploads"
        :columns="uploadColumns"
        :loading="loadingStorage"
        :animated="false"
        :no-data-html="(!storageLoaded || loadingStorage) ? '' : '当前无未完成分片任务'"
      >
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

    <!-- 4. Security Policies -->
    <template v-if="activeTab === 'admin-security'">
      <div style="display: flex; flex-direction: column; gap: 16px;">
        <!-- Password Complexity Policy Card -->
        <va-card class="trans-card" style="padding: 18px;">
          <div style="display: flex; justify-content: space-between; align-items: flex-start; gap: 10px; margin-bottom: 14px; flex-wrap: wrap;">
            <div>
              <h3 style="margin: 0; font-size: 16px;">密码复杂度策略</h3>
              <p style="margin: 4px 0 0; font-size: 12px; color: var(--trans-text-secondary);">
                作用于新建用户、管理员重置密码及用户自助修改密码。
              </p>
            </div>
            <div style="display: flex; gap: 6px;">
              <va-button preset="secondary" size="small" @click="applyPasswordPreset('basic')">基础</va-button>
              <va-button preset="secondary" size="small" @click="applyPasswordPreset('strong')">强密码</va-button>
            </div>
          </div>

          <div style="display: flex; flex-direction: column; gap: 12px;">
            <div style="display: flex; align-items: center; justify-content: space-between; gap: 12px;">
              <span style="font-size: 13px;">最小密码长度（1 ~ 64 位）</span>
              <input
                v-model.number="secPasswordPolicy.min_length"
                type="number"
                min="1"
                max="64"
                class="trans-num-input tabular-nums"
              />
            </div>

            <label class="trans-policy-check">
              <input v-model="secPasswordPolicy.require_uppercase" type="checkbox" />
              <span>必须包含大写字母（A-Z）</span>
            </label>
            <label class="trans-policy-check">
              <input v-model="secPasswordPolicy.require_lowercase" type="checkbox" />
              <span>必须包含小写字母（a-z）</span>
            </label>
            <label class="trans-policy-check">
              <input v-model="secPasswordPolicy.require_digit" type="checkbox" />
              <span>必须包含数字（0-9）</span>
            </label>
            <label class="trans-policy-check">
              <input v-model="secPasswordPolicy.require_special" type="checkbox" />
              <span>必须包含特殊符号（如 !@#$%^&*）</span>
            </label>
            <label class="trans-policy-check">
              <input v-model="secPasswordPolicy.disallow_username" type="checkbox" />
              <span>禁止密码中包含用户名</span>
            </label>

            <div style="display: flex; justify-content: flex-end; margin-top: 6px;">
              <va-button color="primary" size="small" :loading="savingPolicy" @click="saveSecurityPolicies">
                保存安全策略
              </va-button>
            </div>
          </div>
        </va-card>

        <!-- Brute Force Policy Card -->
        <va-card class="trans-card" style="padding: 18px;">
          <div style="margin-bottom: 14px;">
            <h3 style="margin: 0; font-size: 16px;">登录防爆破策略</h3>
            <p style="margin: 4px 0 0; font-size: 12px; color: var(--trans-text-secondary);">
              支持任意网段/地点登录，采用 IP + 账号双维度持久化计数与递增冷却锁定。
            </p>
          </div>

          <div style="display: grid; grid-template-columns: 1fr 1fr; gap: 12px;">
            <div class="trans-field-col">
              <label>单 IP 失败上限（次）</label>
              <input v-model.number="secBrutePolicy.ip_max_failures" type="number" min="3" max="100" class="trans-num-input tabular-nums" />
            </div>
            <div class="trans-field-col">
              <label>单账号失败上限（次）</label>
              <input v-model.number="secBrutePolicy.account_max_failures" type="number" min="3" max="50" class="trans-num-input tabular-nums" />
            </div>
            <div class="trans-field-col">
              <label>统计窗口（分钟）</label>
              <input v-model.number="secBrutePolicy.window_minutes" type="number" min="1" max="60" class="trans-num-input tabular-nums" />
            </div>
            <div class="trans-field-col">
              <label>基础冷却时长（分钟）</label>
              <input v-model.number="secBrutePolicy.lock_minutes" type="number" min="1" max="60" class="trans-num-input tabular-nums" />
            </div>
          </div>

          <div style="margin-top: 12px; font-size: 12px; color: var(--trans-text-secondary); line-height: 1.5;">
            连续触发多次锁定时冷却按倍数递增（最高 30 分钟），成功登录后自动清零；超管可随时手动解锁。
          </div>

          <div style="display: flex; justify-content: flex-end; margin-top: 14px;">
            <va-button color="primary" size="small" :loading="savingPolicy" @click="saveSecurityPolicies">
              保存防爆破阈值
            </va-button>
          </div>
        </va-card>
      </div>
    </template>

    <!-- 5. Active Lockouts & Failures -->
    <va-card v-if="activeTab === 'admin-locks'" class="trans-card" style="padding: 18px; min-height: 360px;">
        <div style="display: flex; justify-content: space-between; align-items: center; margin-bottom: 12px; flex-wrap: wrap; gap: 10px;">
          <div>
            <h3 style="margin: 0; font-size: 16px;">当前受限与异常失败记录</h3>
            <p style="margin: 4px 0 0; font-size: 12px; color: var(--trans-text-secondary);">
              实时展示处于冷却锁定或窗口内存在失败尝试的 IP 与账号。
            </p>
          </div>
          <div style="display: flex; gap: 8px;">
            <va-button preset="secondary" size="small" @click="loadSecurity">刷新</va-button>
            <va-button v-if="securityAttempts.length > 0" color="warning" size="small" @click="unlockAllAttempts">
              一键全部解锁
            </va-button>
          </div>
        </div>

        <div class="trans-fixed-table-wrap">
          <va-inner-loading :loading="loadingSecurity" color="primary">
            <table class="trans-native-table trans-native-table--wide">
              <colgroup>
                <col style="width: 90px;" />
                <col />
                <col style="width: 130px;" />
                <col style="width: 140px;" />
                <col style="width: 150px;" />
                <col style="width: 150px;" />
                <col style="width: 90px;" />
              </colgroup>
              <thead>
                <tr>
                  <th>维度</th>
                  <th>目标账号 / IP</th>
                  <th>当前状态</th>
                  <th>最近来源 IP</th>
                  <th>自动解锁时间</th>
                  <th>最近失败时间</th>
                  <th style="text-align: right;">操作</th>
                </tr>
              </thead>
              <tbody>
                <tr v-if="securityLoaded && !loadingSecurity && securityAttempts.length === 0">
                  <td colspan="7" class="trans-native-table__empty">当前无受限或异常登录记录</td>
                </tr>
                <tr v-for="rowData in securityAttempts" :key="`${rowData.kind}:${rowData.target_key}`">
                  <td>
                    <va-badge
                      :text="rowData.kind === 'account' ? '账号' : '来源 IP'"
                      :color="rowData.kind === 'account' ? 'primary' : 'info'"
                    />
                  </td>
                  <td>
                    <span class="trans-cell-ellipsis" :title="rowData.target_key">{{ rowData.target_key }}</span>
                  </td>
                  <td>
                    <va-chip size="small" :color="rowData.is_locked ? 'danger' : 'warning'" outline>
                      {{ rowData.is_locked ? `已锁定 (Lv.${rowData.lock_level})` : `失败 ${rowData.fail_count} 次` }}
                    </va-chip>
                  </td>
                  <td>
                    <span class="tabular-nums trans-cell-ellipsis" :title="rowData.last_ip || '-'">{{ rowData.last_ip || '-' }}</span>
                  </td>
                  <td>
                    <span class="tabular-nums">{{ rowData.is_locked ? formatTime(rowData.locked_until) : '-' }}</span>
                  </td>
                  <td>
                    <span class="tabular-nums">{{ formatTime(rowData.last_fail_at) }}</span>
                  </td>
                  <td style="text-align: right;">
                    <va-button preset="secondary" size="small" color="primary" @click="unlockAttempt(rowData)">
                      解锁
                    </va-button>
                  </td>
                </tr>
              </tbody>
            </table>
          </va-inner-loading>
        </div>
    </va-card>

    <!-- 6. Audit Logs -->
    <va-card v-if="activeTab === 'admin-audit'" class="trans-card trans-audit-card" style="padding: 18px;">
        <div style="display: flex; justify-content: space-between; align-items: flex-start; margin-bottom: 10px; gap: 12px; flex-wrap: wrap;">
          <div>
            <h3 style="margin: 0; font-size: 16px;">操作审计日志</h3>
            <p style="margin: 4px 0 0; font-size: 12px; color: var(--trans-text-secondary);">
              记录登录认证、爆破拦截、文件传删改移、目录及安全策略变更轨迹。
            </p>
          </div>
          <va-button preset="secondary" size="small" @click="exportAuditLogsCsv">导出 CSV</va-button>
        </div>

        <div style="display: flex; gap: 8px; flex-wrap: wrap; align-items: center; margin-bottom: 12px;">
          <va-input
            v-model="auditQuery"
            placeholder="搜索文件名 / 操作人 / 目标 / IP..."
            clearable
            style="width: 240px;"
            @keydown.enter="loadAuditLogs(1)"
          />
          <select v-model="auditAction" class="trans-native-select" @change="loadAuditLogs(1)">
            <option value="">全部类型</option>
            <option v-for="[act, label] in auditActionOptions" :key="act" :value="act">{{ label }}</option>
          </select>
          <select v-model="auditStatus" class="trans-native-select" @change="loadAuditLogs(1)">
            <option value="">全部状态</option>
            <option value="success">成功</option>
            <option value="failed">失败</option>
            <option value="blocked">已拦截</option>
          </select>
          <select v-model="auditTimePreset" class="trans-native-select" @change="onAuditTimePresetChange">
            <option value="all">全部时间</option>
            <option value="today">今天</option>
            <option value="7d">近 7 天</option>
            <option value="30d">近 30 天</option>
            <option value="custom">自定义时间</option>
          </select>
          <va-button preset="secondary" size="small" @click="loadAuditLogs(1)">检索</va-button>
        </div>

        <div
          v-if="auditTimePreset === 'custom'"
          style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap; margin-bottom: 12px; padding-top: 8px; border-top: 1px dashed var(--trans-border);"
        >
          <span style="font-size: 12px; color: var(--trans-text-secondary);">时间范围：</span>
          <input v-model="auditCustomStart" type="datetime-local" class="trans-date-input" />
          <span style="color: var(--trans-text-secondary);">至</span>
          <input v-model="auditCustomEnd" type="datetime-local" class="trans-date-input" />
          <va-button preset="secondary" size="small" @click="loadAuditLogs(1)">应用筛选</va-button>
        </div>

        <div class="trans-audit-table-wrap trans-fixed-table-wrap">
          <va-inner-loading :loading="loadingAudit" color="primary" style="min-height: 460px;">
            <table class="trans-native-table trans-native-table--wide">
              <colgroup>
                <col style="width: 148px;" />
                <col style="width: 96px;" />
                <col style="width: 132px;" />
                <col />
                <col style="width: 84px;" />
                <col style="width: 132px;" />
                <col style="width: 280px;" />
              </colgroup>
              <thead>
                <tr>
                  <th>时间</th>
                  <th>操作人</th>
                  <th>操作类型</th>
                  <th>操作对象</th>
                  <th>结果</th>
                  <th>来源 IP</th>
                  <th>备注</th>
                </tr>
              </thead>
              <tbody>
                <tr v-if="auditLoaded && !loadingAudit && auditLogs.length === 0">
                  <td colspan="7" class="trans-native-table__empty">暂无审计日志</td>
                </tr>
                <tr v-for="rowData in auditLogs" :key="rowData.id">
                  <td>
                    <span class="tabular-nums" style="font-size: 12px; white-space: nowrap;">{{ formatTime(rowData.created_at) }}</span>
                  </td>
                  <td>
                    <span class="trans-cell-ellipsis" :title="rowData.actor_name || '-'">{{ rowData.actor_name || '-' }}</span>
                  </td>
                  <td>
                    <span class="trans-cell-ellipsis" style="font-size: 12px; font-weight: 600;" :title="formatAuditAction(rowData.action)">
                      {{ formatAuditAction(rowData.action) }}
                    </span>
                  </td>
                  <td>
                    <span class="trans-cell-ellipsis" :title="rowData.target_name || '-'">{{ rowData.target_name || '-' }}</span>
                  </td>
                  <td>
                    <va-chip
                      size="small"
                      outline
                      :color="rowData.status === 'success' ? 'success' : rowData.status === 'blocked' ? 'warning' : 'danger'"
                    >
                      {{ rowData.status === 'success' ? '成功' : rowData.status === 'blocked' ? '已拦截' : '失败' }}
                    </va-chip>
                  </td>
                  <td>
                    <span class="tabular-nums trans-cell-ellipsis" style="font-size: 12px; color: var(--trans-text-secondary);" :title="rowData.ip_addr || '-'">
                      {{ rowData.ip_addr || '-' }}
                    </span>
                  </td>
                  <td>
                    <div style="display: flex; align-items: center; gap: 6px; min-width: 0;">
                      <span class="trans-cell-ellipsis" style="flex: 1; font-size: 12px; color: var(--trans-text-secondary);" :title="rowData.detail || '-'">
                        {{ rowData.detail || '-' }}
                      </span>
                      <va-button
                        v-if="rowData.item_count > 0"
                        preset="plain"
                        size="small"
                        color="primary"
                        :disabled="openingAuditId === rowData.id"
                        style="flex-shrink: 0; padding: 0 2px;"
                        @click="openAuditItemsModal(rowData)"
                      >
                        清单({{ rowData.item_count }})
                      </va-button>
                    </div>
                  </td>
                </tr>
              </tbody>
            </table>
          </va-inner-loading>
        </div>

        <div class="trans-audit-footer">
          <span class="tabular-nums" style="font-size: 12px; color: var(--trans-text-secondary);">
            共 {{ auditTotal }} 条日志
          </span>
          <va-pagination
            v-if="auditTotal > auditPageSize"
            v-model="auditPage"
            :pages="Math.ceil(auditTotal / auditPageSize)"
            :visible-pages="5"
            buttons-preset="secondary"
            color="primary"
            @update:model-value="loadAuditLogs($event)"
          />
        </div>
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
          :label="editingUser ? '重置密码（留空则不修改）' : `初始密码（至少 ${activePasswordPolicy.min_length} 位）`"
        />
        <div
          v-if="!editingUser || userForm.password.length > 0"
          class="trans-pw-rules"
        >
          <div
            v-for="rule in userPasswordChecks"
            :key="rule.key"
            class="trans-pw-rule"
            :class="{ 'trans-pw-rule--ok': rule.passed }"
          >
            <CheckCircle2 v-if="rule.passed" :size="13" />
            <Circle v-else :size="13" />
            <span>{{ rule.label }}</span>
          </div>
        </div>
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

    <!-- Audit Batch Items Detail Modal -->
    <va-modal v-model="auditItemsModalOpen" hide-default-actions allow-body-scroll max-width="820px">
      <div class="trans-audit-items-modal-body">
        <div>
          <h3 style="margin: 0; font-size: 17px;">
            {{ formatAuditAction(auditItemsTarget?.action || '') }}清单（共 {{ auditItemsTarget?.item_count ?? auditItemsTotal }} 项）
          </h3>
          <p v-if="auditItemsTarget" style="margin: 4px 0 0; font-size: 12px; color: var(--trans-text-secondary);">
            操作人：{{ auditItemsTarget.actor_name || '-' }} · 时间：{{ formatTime(auditItemsTarget.created_at) }} · IP：{{ auditItemsTarget.ip_addr || '-' }}
          </p>
        </div>

        <div style="display: flex; gap: 8px; align-items: center;">
          <va-input
            v-model="auditItemsQuery"
            placeholder="在当前清单内搜索文件名或路径..."
            clearable
            style="flex: 1;"
            @keydown.enter="loadAuditItems(1)"
          />
          <va-button preset="secondary" size="small" @click="loadAuditItems(1)">筛选</va-button>
        </div>

        <div class="trans-audit-items-table-wrap">
          <va-inner-loading :loading="loadingAuditItems" color="primary" style="min-height: 100%;">
            <table class="trans-native-table">
              <colgroup>
                <col style="width: 76px;" />
                <col style="width: 44%;" />
                <col />
                <col style="width: 92px;" />
              </colgroup>
              <thead>
                <tr>
                  <th>类型</th>
                  <th>名称</th>
                  <th>目录 / 路径</th>
                  <th style="text-align: right;">大小</th>
                </tr>
              </thead>
              <tbody>
                <tr v-if="!loadingAuditItems && auditItemsList.length === 0">
                  <td colspan="4" class="trans-native-table__empty" style="padding: 36px 10px !important;">
                    无匹配明细记录
                  </td>
                </tr>
                <tr v-for="rowData in auditItemsList" :key="rowData.id">
                  <td>
                    <va-chip size="small" outline :color="rowData.item_type === 'subfolder' ? 'warning' : 'primary'">
                      {{ rowData.item_type === 'subfolder' ? '子目录' : '文件' }}
                    </va-chip>
                  </td>
                  <td>
                    <span class="trans-cell-ellipsis" style="font-weight: 500;" :title="rowData.item_name">{{ rowData.item_name }}</span>
                  </td>
                  <td>
                    <span class="trans-cell-ellipsis" style="font-size: 12px; color: var(--trans-text-secondary);" :title="rowData.item_path || '-'">
                      {{ rowData.item_path || '-' }}
                    </span>
                  </td>
                  <td style="text-align: right;">
                    <span class="tabular-nums" style="font-size: 12px; color: var(--trans-text-secondary);">
                      {{ rowData.item_type === 'subfolder' ? '-' : formatBytes(rowData.size_bytes) }}
                    </span>
                  </td>
                </tr>
              </tbody>
            </table>
          </va-inner-loading>
        </div>

        <div class="trans-audit-items-footer">
          <div style="display: flex; align-items: center; gap: 12px; flex-wrap: wrap;">
            <span class="tabular-nums" style="font-size: 12px; color: var(--trans-text-secondary);">
              匹配 {{ auditItemsTotal }} 条明细
            </span>
            <va-pagination
              v-if="auditItemsTotal > auditItemsPageSize"
              v-model="auditItemsPage"
              :pages="Math.ceil(auditItemsTotal / auditItemsPageSize)"
              :visible-pages="5"
              buttons-preset="secondary"
              color="primary"
              @update:model-value="loadAuditItems($event)"
            />
          </div>
          <div style="display: flex; gap: 8px; align-items: center;">
            <va-button
              preset="secondary"
              size="small"
              :disabled="auditItemsTotal === 0"
              @click="exportAuditItemsCsv"
            >
              导出清单
            </va-button>
            <va-button preset="secondary" size="small" @click="auditItemsModalOpen = false">关闭</va-button>
          </div>
        </div>
      </div>
    </va-modal>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { UserPlus, FolderPlus, Trash2, CheckCircle2, Circle } from 'lucide-vue-next'
import {
  api,
  type ActiveUploadView,
  type AuditLogItemView,
  type AuditLogView,
  type BruteForcePolicy,
  type DiskUsage,
  type FolderPermInput,
  type FolderView,
  type LoginAttemptRecord,
  type PasswordPolicy,
  type UserWithPerms,
} from '../api/client'
import { formatBytes, formatTime } from '../utils/format'
import { evaluatePasswordChecks } from '../utils/passwordPolicy'

const props = defineProps<{
  activeTab: 'admin-users' | 'admin-folders' | 'admin-storage' | 'admin-security' | 'admin-locks' | 'admin-audit'
  folders: FolderView[]
}>()

const emit = defineEmits<{
  (e: 'refresh-folders'): void
  (e: 'refresh-storage', usage: DiskUsage): void
  (e: 'refresh-locks', lockedCount: number): void
  (e: 'notify', msg: string, color?: string): void
}>()

const users = ref<UserWithPerms[]>([])
const loadingUsers = ref(false)
const usersLoaded = ref(false)
const storage = ref<DiskUsage | null>(null)
const activeUploads = ref<ActiveUploadView[]>([])
const loadingStorage = ref(false)
const storageLoaded = ref(false)
const gcLoading = ref(false)

const userModalOpen = ref(false)
const editingUser = ref<UserWithPerms | null>(null)
const savingUser = ref(false)
const userForm = reactive({
  username: '',
  password: '',
  permissions: [] as FolderPermInput[],
})

const activePasswordPolicy = ref<PasswordPolicy>({
  min_length: 6,
  require_uppercase: false,
  require_lowercase: false,
  require_digit: false,
  require_special: false,
  disallow_username: false,
})

const userPasswordChecks = computed(() =>
  evaluatePasswordChecks(
    userForm.password,
    editingUser.value ? editingUser.value.username : userForm.username,
    activePasswordPolicy.value,
  ),
)

const secPasswordPolicy = reactive<PasswordPolicy>({
  min_length: 6,
  require_uppercase: false,
  require_lowercase: false,
  require_digit: false,
  require_special: false,
  disallow_username: false,
})
const secBrutePolicy = reactive<BruteForcePolicy>({
  ip_max_failures: 10,
  account_max_failures: 5,
  window_minutes: 5,
  lock_minutes: 5,
})
const securityAttempts = ref<LoginAttemptRecord[]>([])
const loadingSecurity = ref(false)
const securityLoaded = ref(false)
const savingPolicy = ref(false)

const auditLogs = ref<AuditLogView[]>([])
const auditTotal = ref(0)
const auditPage = ref(1)
const auditPageSize = 20
const auditQuery = ref('')
const auditAction = ref('')
const auditStatus = ref('')
const auditTimePreset = ref<'all' | 'today' | '7d' | '30d' | 'custom'>('all')
const auditCustomStart = ref('')
const auditCustomEnd = ref('')
const loadingAudit = ref(false)
const auditLoaded = ref(false)

const auditItemsModalOpen = ref(false)
const auditItemsTarget = ref<AuditLogView | null>(null)
const auditItemsList = ref<AuditLogItemView[]>([])
const auditItemsTotal = ref(0)
const auditItemsPage = ref(1)
const auditItemsPageSize = 50
const auditItemsQuery = ref('')
const loadingAuditItems = ref(false)
const openingAuditId = ref<number | null>(null)
let auditItemsRequestSeq = 0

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
    usersLoaded.value = true
  }
}

async function loadStorageAndActive() {
  loadingStorage.value = true
  try {
    const [st, up] = await Promise.all([api.adminStorage(), api.listActiveUploads(true)])
    storage.value = st
    activeUploads.value = up
    emit('refresh-storage', st)
  } catch (err: any) {
    emit('notify', err?.message || '加载存储信息失败', 'danger')
  } finally {
    loadingStorage.value = false
    storageLoaded.value = true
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

async function openCreateUser() {
  editingUser.value = null
  userForm.username = ''
  userForm.password = ''
  userForm.permissions = buildPermMatrix([])
  try {
    activePasswordPolicy.value = await api.getPasswordPolicy()
  } catch {
    // keep current
  }
  userModalOpen.value = true
}

async function openEditUser(u: UserWithPerms) {
  editingUser.value = u
  userForm.username = u.username
  userForm.password = ''
  userForm.permissions = buildPermMatrix(u.permissions)
  try {
    activePasswordPolicy.value = await api.getPasswordPolicy()
  } catch {
    // keep current
  }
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

function applyPasswordPreset(preset: 'basic' | 'strong') {
  if (preset === 'basic') {
    secPasswordPolicy.min_length = 6
    secPasswordPolicy.require_uppercase = false
    secPasswordPolicy.require_lowercase = false
    secPasswordPolicy.require_digit = false
    secPasswordPolicy.require_special = false
    secPasswordPolicy.disallow_username = false
  } else {
    secPasswordPolicy.min_length = 10
    secPasswordPolicy.require_uppercase = true
    secPasswordPolicy.require_lowercase = true
    secPasswordPolicy.require_digit = true
    secPasswordPolicy.require_special = true
    secPasswordPolicy.disallow_username = true
  }
}

async function loadSecurity() {
  loadingSecurity.value = true
  try {
    const res = await api.getAdminSecurity()
    Object.assign(secPasswordPolicy, res.password_policy)
    Object.assign(secBrutePolicy, res.brute_force_policy)
    activePasswordPolicy.value = { ...res.password_policy }
    securityAttempts.value = res.attempts
    emit('refresh-locks', res.attempts.filter((a) => a.is_locked).length)
  } catch (err: any) {
    emit('notify', err?.message || '加载安全配置失败', 'danger')
  } finally {
    loadingSecurity.value = false
    securityLoaded.value = true
  }
}

async function saveSecurityPolicies() {
  savingPolicy.value = true
  try {
    const normalizedLength = Math.max(1, Math.min(64, Math.floor(Number(secPasswordPolicy.min_length) || 1)))
    secPasswordPolicy.min_length = normalizedLength
    const res = await api.updateSecurityPolicy({
      password_policy: { ...secPasswordPolicy },
      brute_force_policy: { ...secBrutePolicy },
    })
    Object.assign(secPasswordPolicy, res.password_policy)
    Object.assign(secBrutePolicy, res.brute_force_policy)
    activePasswordPolicy.value = { ...res.password_policy }
    emit('notify', '安全策略已保存并立即生效', 'success')
    void loadAuditLogs(1)
  } catch (err: any) {
    emit('notify', err?.message || '保存安全策略失败', 'danger')
  } finally {
    savingPolicy.value = false
  }
}

async function unlockAttempt(rec: LoginAttemptRecord) {
  try {
    await api.unlockSecurity({ kind: rec.kind, target_key: rec.target_key })
    emit('notify', `已解锁 ${rec.target_key}`, 'success')
    await loadSecurity()
    void loadAuditLogs(1)
  } catch (err: any) {
    emit('notify', err?.message || '解锁失败', 'danger')
  }
}

async function unlockAllAttempts() {
  try {
    await api.unlockSecurity({ unlock_all: true })
    emit('notify', '已清除全部防爆破锁定记录', 'success')
    await loadSecurity()
    void loadAuditLogs(1)
  } catch (err: any) {
    emit('notify', err?.message || '解锁失败', 'danger')
  }
}

function resolveAuditTimeBounds(): { start_time: number | null; end_time: number | null } {
  const nowSec = Math.floor(Date.now() / 1000)
  if (auditTimePreset.value === 'today') {
    const d = new Date()
    d.setHours(0, 0, 0, 0)
    return { start_time: Math.floor(d.getTime() / 1000), end_time: null }
  }
  if (auditTimePreset.value === '7d') {
    return { start_time: nowSec - 7 * 24 * 3600, end_time: null }
  }
  if (auditTimePreset.value === '30d') {
    return { start_time: nowSec - 30 * 24 * 3600, end_time: null }
  }
  if (auditTimePreset.value === 'custom') {
    const parseLocal = (val: string) => {
      if (!val) return null
      const ms = Date.parse(val)
      return Number.isFinite(ms) ? Math.floor(ms / 1000) : null
    }
    return { start_time: parseLocal(auditCustomStart.value), end_time: parseLocal(auditCustomEnd.value) }
  }
  return { start_time: null, end_time: null }
}

function onAuditTimePresetChange() {
  if (auditTimePreset.value !== 'custom') {
    void loadAuditLogs(1)
  }
}

async function loadAuditLogs(targetPage = auditPage.value) {
  loadingAudit.value = true
  auditPage.value = targetPage
  const { start_time, end_time } = resolveAuditTimeBounds()
  try {
    const res = await api.listAuditLogs({
      q: auditQuery.value,
      action: auditAction.value,
      status: auditStatus.value,
      start_time,
      end_time,
      page: auditPage.value,
      page_size: auditPageSize,
    })
    auditLogs.value = res.items
    auditTotal.value = res.total
  } catch (err: any) {
    emit('notify', err?.message || '加载审计日志失败', 'danger')
  } finally {
    loadingAudit.value = false
    auditLoaded.value = true
  }
}

function triggerCsvDownload(url: string) {
  const a = document.createElement('a')
  a.href = url
  a.style.display = 'none'
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
}

function exportAuditLogsCsv() {
  const { start_time, end_time } = resolveAuditTimeBounds()
  const url = api.auditLogsExportUrl({
    q: auditQuery.value,
    action: auditAction.value,
    status: auditStatus.value,
    start_time,
    end_time,
  })
  triggerCsvDownload(url)
}

function exportAuditItemsCsv() {
  if (!auditItemsTarget.value) return
  triggerCsvDownload(api.auditLogItemsExportUrl(auditItemsTarget.value.id, auditItemsQuery.value))
}

async function openAuditItemsModal(row: AuditLogView) {
  if (openingAuditId.value === row.id) return
  const reqSeq = ++auditItemsRequestSeq
  openingAuditId.value = row.id
  try {
    const res = await api.listAuditLogItems(row.id, {
      q: '',
      page: 1,
      page_size: auditItemsPageSize,
    })
    if (reqSeq !== auditItemsRequestSeq) return
    auditItemsQuery.value = ''
    auditItemsPage.value = 1
    auditItemsTarget.value = res.audit
    auditItemsList.value = res.items
    auditItemsTotal.value = res.total
    auditItemsModalOpen.value = true
  } catch (err: any) {
    if (reqSeq === auditItemsRequestSeq) {
      emit('notify', err?.message || '加载审计清单失败', 'danger')
    }
  } finally {
    if (reqSeq === auditItemsRequestSeq) {
      openingAuditId.value = null
    }
  }
}

async function loadAuditItems(targetPage = auditItemsPage.value) {
  if (!auditItemsTarget.value) return
  const reqSeq = ++auditItemsRequestSeq
  loadingAuditItems.value = true
  auditItemsPage.value = targetPage
  try {
    const res = await api.listAuditLogItems(auditItemsTarget.value.id, {
      q: auditItemsQuery.value,
      page: auditItemsPage.value,
      page_size: auditItemsPageSize,
    })
    if (reqSeq !== auditItemsRequestSeq) return
    auditItemsTarget.value = res.audit
    auditItemsList.value = res.items
    auditItemsTotal.value = res.total
  } catch (err: any) {
    if (reqSeq === auditItemsRequestSeq) {
      emit('notify', err?.message || '加载审计清单失败', 'danger')
    }
  } finally {
    if (reqSeq === auditItemsRequestSeq) {
      loadingAuditItems.value = false
    }
  }
}

const AUDIT_ACTION_LABELS: Record<string, string> = {
  login_success: '登录成功',
  login_failed: '登录失败',
  login_blocked: '防爆破拦截',
  logout: '退出登录',
  password_changed: '修改密码',
  upload_complete: '上传完成',
  upload_batch: '批量/文件夹上传',
  file_download: '下载文件',
  batch_download: '打包下载',
  file_update: '编辑/移动文件',
  file_delete: '删除文件',
  batch_delete: '批量删除',
  batch_move: '批量移动',
  folder_create: '创建目录空间',
  folder_update: '修改目录空间',
  folder_delete: '删除目录空间',
  subfolder_create: '创建子文件夹',
  subfolder_update: '修改/移动子文件夹',
  subfolder_delete: '删除子文件夹',
  user_create: '新建用户',
  user_update: '编辑用户',
  user_delete: '删除用户',
  security_policy_update: '修改安全策略',
  security_unlock: '防爆破解锁',
}

const auditActionOptions = Object.entries(AUDIT_ACTION_LABELS)

function formatAuditAction(action: string): string {
  return AUDIT_ACTION_LABELS[action] || action
}

function loadTabData(tab: string) {
  if (tab === 'admin-users') void loadUsers()
  if (tab === 'admin-storage') void loadStorageAndActive()
  if (tab === 'admin-security' || tab === 'admin-locks') void loadSecurity()
  if (tab === 'admin-audit') void loadAuditLogs(1)
}

watch(
  () => props.activeTab,
  (tab) => {
    loadTabData(tab)
  },
)

onMounted(() => {
  loadTabData(props.activeTab)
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
.trans-policy-check {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  cursor: pointer;
}
.trans-field-col {
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.trans-field-col label {
  font-size: 12px;
  color: var(--trans-text-secondary);
}
.trans-num-input {
  width: 92px;
  padding: 6px 8px;
  border: 1px solid var(--trans-border);
  border-radius: 6px;
  background: var(--trans-bg-canvas);
  color: var(--trans-text-primary);
  font-size: 13px;
}
.trans-native-select {
  height: 32px;
  padding: 0 10px;
  border: 1px solid var(--trans-border);
  border-radius: 6px;
  background: var(--trans-bg-canvas);
  color: var(--trans-text-primary);
  font-size: 13px;
}
.trans-date-input {
  height: 30px;
  padding: 0 8px;
  border: 1px solid var(--trans-border);
  border-radius: 6px;
  background: var(--trans-bg-canvas);
  color: var(--trans-text-primary);
  font-size: 12px;
}
.trans-pw-rules {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 10px;
  border-radius: 8px;
  background: rgba(107, 104, 96, 0.06);
  border: 1px solid var(--trans-border);
}
.trans-pw-rule {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--trans-text-secondary);
}
.trans-pw-rule--ok {
  color: var(--trans-success);
}
.trans-fixed-table-wrap {
  width: 100%;
  overflow-x: auto;
}
.trans-native-table {
  width: 100%;
  border-collapse: collapse;
  table-layout: fixed;
  color: var(--trans-text-primary);
}
.trans-native-table--wide {
  min-width: 920px;
}
.trans-native-table th {
  padding: 10px;
  text-align: left;
  vertical-align: middle;
  font-size: 11px;
  font-weight: 700;
  line-height: 1.6;
  letter-spacing: 0.4px;
  color: var(--trans-text-secondary);
  border-bottom: 1px solid var(--trans-border);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.trans-native-table td {
  padding: 10px;
  text-align: left;
  vertical-align: middle;
  font-size: 14px;
  border-bottom: 1px solid var(--trans-border);
  overflow: hidden;
}
.trans-native-table tbody tr:last-child td {
  border-bottom: none;
}
.trans-native-table__empty {
  text-align: center !important;
  color: var(--trans-text-secondary);
  padding: 48px 10px !important;
}
.trans-audit-card {
  width: 100%;
  min-height: calc(100vh - 96px);
  display: flex;
  flex-direction: column;
}
.trans-audit-table-wrap {
  flex: 1;
  min-height: 460px;
}
.trans-audit-footer {
  display: flex;
  justify-content: space-between;
  align-items: center;
  min-height: 36px;
  margin-top: auto;
  padding-top: 12px;
  gap: 10px;
  flex-wrap: wrap;
}
.trans-audit-items-modal-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  width: 100%;
}
.trans-audit-items-table-wrap {
  height: min(400px, 56vh);
  overflow-y: auto;
  overflow-x: hidden;
  scrollbar-gutter: stable;
  border: 1px solid var(--trans-border);
  border-radius: 8px;
}
.trans-audit-items-footer {
  display: flex;
  justify-content: space-between;
  align-items: center;
  min-height: 36px;
  gap: 10px;
  flex-wrap: wrap;
}
.trans-cell-ellipsis {
  display: block;
  width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
