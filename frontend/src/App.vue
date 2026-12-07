<template>
  <va-layout :left="{ fixed: true, absolute: isMobile, order: 2 }" :top="{ fixed: true, order: 1 }">
    <template #top>
      <TopNavbar
        :user="user"
        :is-dark="isDark"
        @toggle-sidebar="sidebarOpen = !sidebarOpen"
        @toggle-theme="toggleTheme"
        @open-login="openAuthModal('login')"
        @open-password="openAuthModal('password')"
        @logout="handleLogout"
        @go-home="selectFolder(null)"
        @jump-to-upload="selectFolder"
      />
    </template>

    <template #left>
      <SidebarNav
        v-show="sidebarOpen"
        :folders="folders"
        :selected-folder-id="selectedFolderId"
        :active-view="activeView"
        :is-super-admin="user?.role === 'super_admin'"
        :disk-usage="diskUsage"
        @select-folder="selectFolder"
        @select-admin="selectAdmin"
      />
    </template>

    <template #content>
      <main style="padding: 18px 20px; max-width: 1440px; margin: 0 auto;">
        <FileWorkspace
          v-if="activeView === 'files'"
          ref="workspaceRef"
          :folders="folders"
          :selected-folder-id="selectedFolderId"
          @upload-files="handleUploadFiles"
          @refresh-folders="refreshFolders"
          @notify="notify"
        />

        <AdminConsole
          v-else-if="user?.role === 'super_admin'"
          :active-tab="activeView"
          :folders="folders"
          @update:active-tab="activeView = $event"
          @refresh-folders="refreshFolders"
          @refresh-storage="onAdminStorageRefreshed"
          @notify="notify"
        />
      </main>
    </template>
  </va-layout>

  <LoginModal
    v-model="authModalOpen"
    :mode="authModalMode"
    @success="onAuthSuccess"
  />
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useColors, useToast } from 'vuestic-ui'
import { api, type DiskUsage, type FolderView, type UserInfo } from './api/client'
import { useUploadManager } from './composables/useUploadManager'
import TopNavbar from './components/TopNavbar.vue'
import SidebarNav from './components/SidebarNav.vue'
import FileWorkspace from './components/FileWorkspace.vue'
import LoginModal from './components/LoginModal.vue'
import AdminConsole from './components/AdminConsole.vue'

const { applyPreset } = useColors()
const { init: initToast } = useToast()

const user = ref<UserInfo | null>(null)
const folders = ref<FolderView[]>([])
const selectedFolderId = ref<number | null>(null)
const activeView = ref<'files' | 'admin-users' | 'admin-folders' | 'admin-storage'>('files')
const diskUsage = ref<DiskUsage | null>(null)

const windowWidth = ref(typeof window !== 'undefined' ? window.innerWidth : 1280)
const isMobile = computed(() => windowWidth.value < 860)
const sidebarOpen = ref(windowWidth.value >= 860)
const isDark = ref(false)

const authModalOpen = ref(false)
const authModalMode = ref<'login' | 'password'>('login')

const workspaceRef = ref<InstanceType<typeof FileWorkspace> | null>(null)

const {
  setHandlers: setUploadHandlers,
  enqueueFiles,
  syncActiveFromServer,
  clearAllOnLogout,
} = useUploadManager()

function onResize() {
  windowWidth.value = window.innerWidth
}

function notify(message: string, color = 'info') {
  initToast({
    message,
    color,
    duration: 3200,
    position: 'top-right',
  })
}

function toggleTheme() {
  isDark.value = !isDark.value
  applyPreset(isDark.value ? 'warmDark' : 'warmPaper')
  document.documentElement.classList.toggle('trans-dark', isDark.value)
}

function openAuthModal(mode: 'login' | 'password') {
  authModalMode.value = mode
  authModalOpen.value = true
}

function selectFolder(folderId: number | null) {
  selectedFolderId.value = folderId
  activeView.value = 'files'
  if (isMobile.value) sidebarOpen.value = false
}

function selectAdmin(view: 'admin-users' | 'admin-folders' | 'admin-storage') {
  activeView.value = view
  if (isMobile.value) sidebarOpen.value = false
}

async function refreshFolders() {
  try {
    folders.value = await api.listFolders()
    if (selectedFolderId.value != null && !folders.value.some((f) => f.id === selectedFolderId.value)) {
      selectedFolderId.value = null
    }
  } catch (err: any) {
    notify(err?.message || '加载目录失败', 'danger')
  }
}

async function refreshAdminStorage() {
  if (user.value?.role !== 'super_admin') {
    diskUsage.value = null
    return
  }
  try {
    diskUsage.value = await api.adminStorage()
  } catch {
    // Ignore transient failure
  }
}

async function bootstrap() {
  try {
    const me = await api.me()
    user.value = me.authenticated ? me.user : null
  } catch {
    user.value = null
  }
  await refreshFolders()
  await refreshAdminStorage()
  if (user.value) {
    await syncActiveFromServer()
  }
}

function onAdminStorageRefreshed(usage: DiskUsage) {
  diskUsage.value = usage
  if (user.value) {
    void syncActiveFromServer()
  }
}

async function onAuthSuccess(loggedUser?: UserInfo) {
  if (authModalMode.value === 'login' && loggedUser) {
    user.value = loggedUser
    notify(`欢迎回来，${loggedUser.username}`, 'success')
    await refreshFolders()
    await refreshAdminStorage()
    await workspaceRef.value?.loadFiles(1)
    await syncActiveFromServer()
  } else {
    notify('密码修改成功', 'success')
  }
}

async function handleLogout() {
  await api.logout()
  user.value = null
  diskUsage.value = null
  activeView.value = 'files'
  selectedFolderId.value = null
  clearAllOnLogout()
  await refreshFolders()
  await workspaceRef.value?.loadFiles(1)
  notify('已退出登录', 'info')
}

function handleUploadFiles(fileList: FileList, folderId: number, folderName: string) {
  enqueueFiles(fileList, folderId, folderName, user.value?.username || '当前用户')
}

async function onUploadCompleted() {
  await refreshFolders()
  await refreshAdminStorage()
  await workspaceRef.value?.loadFiles()
}

setUploadHandlers({
  onCompleted: onUploadCompleted,
  onNotify: notify,
})

onMounted(() => {
  window.addEventListener('resize', onResize)
  void bootstrap()
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', onResize)
})
</script>
