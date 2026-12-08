<template>
  <va-modal
    :model-value="modelValue"
    hide-default-actions
    allow-body-scroll
    size="small"
    @update:model-value="$emit('update:modelValue', $event)"
  >
    <div style="padding: 4px 2px;">
      <h3 style="margin: 0 0 6px; font-size: 18px; font-weight: 700;">
        {{ mode === 'login' ? '登录 Trans 工作台' : '修改当前密码' }}
      </h3>
      <p style="margin: 0 0 18px; font-size: 13px; color: var(--trans-text-secondary);">
        {{ mode === 'login' ? '未登录访客可浏览与下载公开目录；登录后解锁授权目录及上传管理权限。' : '修改后当前设备会话保持有效，请妥善保管新密码。' }}
      </p>

      <form style="display: flex; flex-direction: column; gap: 14px;" @submit.prevent="handleSubmit">
        <template v-if="mode === 'login'">
          <va-input
            v-model="username"
            label="用户名"
            placeholder="请输入账号名"
            autocomplete="username"
            required
          />
          <va-input
            v-model="password"
            type="password"
            label="密码"
            placeholder="请输入密码"
            autocomplete="current-password"
            required
          />
        </template>
        <template v-else>
          <va-input
            v-model="oldPassword"
            type="password"
            label="原密码"
            autocomplete="current-password"
            required
          />
          <va-input
            v-model="newPassword"
            type="password"
            :label="`新密码（至少 ${passwordPolicy.min_length} 位）`"
            autocomplete="new-password"
            required
          />
          <div class="trans-pw-rules">
            <div
              v-for="rule in passwordChecks"
              :key="rule.key"
              class="trans-pw-rule"
              :class="{ 'trans-pw-rule--ok': rule.passed }"
            >
              <CheckCircle2 v-if="rule.passed" :size="13" />
              <Circle v-else :size="13" />
              <span>{{ rule.label }}</span>
            </div>
          </div>
        </template>

        <div class="trans-modal-footer">
          <div class="trans-modal-error-slot">
            <div v-if="errorMsg" class="trans-modal-error" :title="errorMsg">
              <AlertCircle :size="14" style="flex-shrink: 0;" />
              <span class="trans-modal-error__text">{{ errorMsg }}</span>
            </div>
          </div>
          <div class="trans-modal-actions">
            <va-button preset="secondary" type="button" @click="$emit('update:modelValue', false)">
              取消
            </va-button>
            <va-button color="primary" type="submit" :loading="loading">
              {{ mode === 'login' ? '立即登录' : '确认修改' }}
            </va-button>
          </div>
        </div>
      </form>
    </div>
  </va-modal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { AlertCircle, CheckCircle2, Circle } from 'lucide-vue-next'
import { api, type PasswordPolicy, type UserInfo } from '../api/client'
import { evaluatePasswordChecks } from '../utils/passwordPolicy'

const props = defineProps<{
  modelValue: boolean
  mode: 'login' | 'password'
  currentUsername?: string
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', v: boolean): void
  (e: 'success', user?: UserInfo): void
}>()

const username = ref('')
const password = ref('')
const oldPassword = ref('')
const newPassword = ref('')
const errorMsg = ref('')
const loading = ref(false)
const passwordPolicy = ref<PasswordPolicy>({
  min_length: 6,
  require_uppercase: false,
  require_lowercase: false,
  require_digit: false,
  require_special: false,
  disallow_username: false,
})

const passwordChecks = computed(() =>
  evaluatePasswordChecks(newPassword.value, props.currentUsername || '', passwordPolicy.value),
)

watch(
  () => props.modelValue,
  async (open) => {
    if (open) {
      errorMsg.value = ''
      password.value = ''
      oldPassword.value = ''
      newPassword.value = ''
      if (props.mode === 'password') {
        try {
          passwordPolicy.value = await api.getPasswordPolicy()
        } catch {
          // Keep default fallback
        }
      }
    }
  },
)

async function handleSubmit() {
  errorMsg.value = ''
  loading.value = true
  try {
    if (props.mode === 'login') {
      const res = await api.login(username.value, password.value)
      emit('update:modelValue', false)
      emit('success', res.user)
    } else {
      await api.changePassword(oldPassword.value, newPassword.value)
      emit('update:modelValue', false)
      emit('success')
    }
  } catch (err: any) {
    errorMsg.value = err?.message || '操作失败'
  } finally {
    loading.value = false
  }
}
</script>

<style scoped>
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

.trans-modal-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  height: 36px;
  margin-top: 6px;
}

.trans-modal-error-slot {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
}

.trans-modal-error {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--trans-danger);
  font-size: 12px;
  line-height: 1.3;
  min-width: 0;
}

.trans-modal-error__text {
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
  word-break: break-word;
}

.trans-modal-actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
}
</style>
