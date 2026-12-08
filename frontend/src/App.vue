<template>
  <div class="trans-shell">
    <header class="trans-shell-top">
      <TopNavbar
        :user="user"
        :is-dark="isDark"
        @toggle-sidebar="sidebarOpen = !sidebarOpen"
        @toggle-theme="toggleTheme"
        @open-login="openAuthModal('login')"
        @open-password="openAuthModal('password')"
        @logout="handleLogout"
        @go-home="goHome"
        @jump-to-upload="selectFolder"
      />
    </header>

    <div
      class="trans-shell-body"
      :class="{ 'trans-shell-body--with-sidebar': sidebarOpen && !isMobile }"
    >
      <div
        v-if="isMobile && sidebarOpen"
        class="trans-shell-backdrop"
        @click="sidebarOpen = false"
      />
      <aside
        v-show="sidebarOpen"
        class="trans-shell-sidebar"
        :class="{ 'trans-shell-sidebar--mobile': isMobile }"
      >
        <SidebarNav
          :folders="folders"
          :selected-folder-id="selectedFolderId"
          :active-view="activeView"
          :is-super-admin="user?.role === 'super_admin'"
          :disk-usage="diskUsage"
          :locked-count="lockedCount"
          @select-folder="selectFolder"
          @select-admin="selectAdmin"
        />
      </aside>

      <div class="trans-shell-content">
        <main class="trans-main">
          <div
            v-if="!bootstrapped"
            class="trans-card trans-bootstrap-placeholder"
            aria-busy="true"
          >
            <va-inner-loading loading color="primary" style="width: 100%; min-height: calc(100vh - 96px);" />
          </div>

          <FileWorkspace
            v-else-if="activeView === 'files'"
            ref="workspaceRef"
            :folders="folders"
            :selected-folder-id="selectedFolderId"
            :selected-subfolder-id="selectedSubfolderId"
            @select-subfolder="selectSubfolder"
            @upload-entries="handleUploadEntries"
            @refresh-folders="refreshFolders"
            @notify="notify"
          />

          <AdminConsole
            v-else-if="user?.role === 'super_admin'"
            :active-tab="activeView"
            :folders="folders"
            @refresh-folders="refreshFolders"
            @refresh-storage="onAdminStorageRefreshed"
            @refresh-locks="lockedCount = $event"
            @notify="notify"
          />
        </main>
      </div>
    </div>
  </div>

  <LoginModal
    v-model="authModalOpen"
    :mode="authModalMode"
    :current-username="user?.username"
    @success="onAuthSuccess"
  />
</template>

<script setup lang="ts">
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, ref } from 'vue'
import { useColors, useToast } from 'vuestic-ui'
import { api, type DiskUsage, type FolderView, type UserInfo } from './api/client'
import { useUploadManager, type EnqueueUploadEntry } from './composables/useUploadManager'
import TopNavbar from './components/TopNavbar.vue'
import SidebarNav from './components/SidebarNav.vue'
import FileWorkspace from './components/FileWorkspace.vue'
import LoginModal from './components/LoginModal.vue'

const loadAdminConsole = () => import('./components/AdminConsole.vue')
const AdminConsole = defineAsyncComponent(loadAdminConsole)

const { applyPreset } = useColors()
const { init: initToast, closeAll: closeAllToasts } = useToast()

type ActiveView = 'files' | 'admin-users' | 'admin-folders' | 'admin-storage' | 'admin-security' | 'admin-locks' | 'admin-audit'
const ADMIN_VIEWS = new Set<ActiveView>([
  'admin-users',
  'admin-folders',
  'admin-storage',
  'admin-security',
  'admin-locks',
  'admin-audit',
])

function parseRouteFromUrl(): { view: ActiveView; folderId: number | null; subfolderId: number | null } {
  if (typeof window === 'undefined') {
    return { view: 'files', folderId: null, subfolderId: null }
  }
  const params = new URLSearchParams(window.location.search)
  const rawView = params.get('view') as ActiveView | null
  if (rawView && ADMIN_VIEWS.has(rawView)) {
    return { view: rawView, folderId: null, subfolderId: null }
  }
  const rawFolder = params.get('folder')
  let folderId: number | null = null
  if (rawFolder) {
    const parsed = Number(rawFolder)
    if (Number.isInteger(parsed) && parsed > 0) {
      folderId = parsed
    }
  }
  let subfolderId: number | null = null
  const rawSub = params.get('sub')
  if (rawSub && folderId != null) {
    const parsedSub = Number(rawSub)
    if (Number.isInteger(parsedSub) && parsedSub > 0) {
      subfolderId = parsedSub
    }
  }
  return { view: 'files', folderId, subfolderId }
}

function buildUrlForState(view: ActiveView, folderId: number | null, subfolderId: number | null): string {
  if (typeof window === 'undefined') return '/'
  const url = new URL(window.location.href)
  url.searchParams.delete('view')
  url.searchParams.delete('folder')
  url.searchParams.delete('sub')
  if (view !== 'files') {
    url.searchParams.set('view', view)
  } else if (folderId != null) {
    url.searchParams.set('folder', String(folderId))
    if (subfolderId != null && subfolderId > 0) {
      url.searchParams.set('sub', String(subfolderId))
    }
  }
  return `${url.pathname}${url.search}${url.hash}`
}

const initialRoute = parseRouteFromUrl()
if (ADMIN_VIEWS.has(initialRoute.view)) {
  void loadAdminConsole()
}

const bootstrapped = ref(false)
const user = ref<UserInfo | null>(null)
const folders = ref<FolderView[]>([])
const selectedFolderId = ref<number | null>(initialRoute.folderId)
const selectedSubfolderId = ref<number | null>(initialRoute.subfolderId)
const activeView = ref<ActiveView>(initialRoute.view)
const diskUsage = ref<DiskUsage | null>(null)
const lockedCount = ref(0)

const windowWidth = ref(typeof window !== 'undefined' ? window.innerWidth : 1280)
const isMobile = computed(() => windowWidth.value < 860)
const sidebarOpen = ref(windowWidth.value >= 860)
const isDark = ref(false)

const authModalOpen = ref(false)
const authModalMode = ref<'login' | 'password'>('login')

const workspaceRef = ref<InstanceType<typeof FileWorkspace> | null>(null)

const {
  setHandlers: setUploadHandlers,
  enqueueEntries,
  syncActiveFromServer,
  clearAllOnLogout,
} = useUploadManager()

function onResize() {
  windowWidth.value = window.innerWidth
}

function notify(message: string, color = 'info') {
  closeAllToasts()
  initToast({
    message,
    color,
    duration: color === 'danger' ? 3000 : 1800,
    position: 'top-center',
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

function syncUrl(replace = false) {
  if (typeof window === 'undefined') return
  const target = buildUrlForState(activeView.value, selectedFolderId.value, selectedSubfolderId.value)
  const current = `${window.location.pathname}${window.location.search}${window.location.hash}`
  if (target === current) return
  if (replace) {
    window.history.replaceState(null, '', target)
  } else {
    window.history.pushState(null, '', target)
  }
}

function onPopState() {
  const next = parseRouteFromUrl()
  if (next.view !== 'files' && user.value?.role !== 'super_admin') {
    activeView.value = 'files'
    selectedFolderId.value = folders.value[0]?.id ?? null
    selectedSubfolderId.value = null
    syncUrl(true)
    return
  }
  if (next.view === 'files' && folders.value.length > 0) {
    if (next.folderId == null || !folders.value.some((f) => f.id === next.folderId)) {
      activeView.value = 'files'
      selectedFolderId.value = folders.value[0].id
      selectedSubfolderId.value = null
      syncUrl(true)
      return
    }
  }
  activeView.value = next.view
  selectedFolderId.value = next.folderId
  selectedSubfolderId.value = next.subfolderId
}

function goHome() {
  selectFolder(folders.value[0]?.id ?? null)
}

function selectFolder(folderId: number | null) {
  selectedFolderId.value = folderId ?? folders.value[0]?.id ?? null
  selectedSubfolderId.value = null
  activeView.value = 'files'
  syncUrl(false)
  if (isMobile.value) sidebarOpen.value = false
}

function selectSubfolder(subfolderId: number | null) {
  selectedSubfolderId.value = subfolderId
  activeView.value = 'files'
  syncUrl(false)
}

function selectAdmin(view: 'admin-users' | 'admin-folders' | 'admin-storage' | 'admin-security' | 'admin-locks' | 'admin-audit') {
  activeView.value = view
  syncUrl(false)
  if (isMobile.value) sidebarOpen.value = false
}

async function refreshFolders(prefetched?: FolderView[]) {
  try {
    folders.value = prefetched ?? (await api.listFolders())
    if (folders.value.length === 0) {
      selectedFolderId.value = null
      selectedSubfolderId.value = null
      syncUrl(true)
    } else if (
      selectedFolderId.value == null ||
      !folders.value.some((f) => f.id === selectedFolderId.value)
    ) {
      selectedFolderId.value = folders.value[0].id
      selectedSubfolderId.value = null
      syncUrl(true)
    }
  } catch (err: any) {
    notify(err?.message || '加载目录失败', 'danger')
  }
}

async function refreshAdminStorage() {
  if (user.value?.role !== 'super_admin') {
    diskUsage.value = null
    lockedCount.value = 0
    return
  }
  try {
    const [usage, sec] = await Promise.all([api.adminStorage(), api.getAdminSecurity()])
    diskUsage.value = usage
    lockedCount.value = sec.attempts.filter((a) => a.is_locked).length
  } catch {
    // Ignore transient failure
  }
}

async function bootstrap() {
  try {
    const adminPreloadPromise = ADMIN_VIEWS.has(activeView.value)
      ? loadAdminConsole().catch(() => undefined)
      : Promise.resolve()
    const [meRes, foldersRes] = await Promise.allSettled([api.me(), api.listFolders()])
    await adminPreloadPromise
    if (meRes.status === 'fulfilled') {
      user.value = meRes.value.authenticated ? meRes.value.user : null
    } else {
      user.value = null
    }
    if (activeView.value !== 'files' && user.value?.role !== 'super_admin') {
      activeView.value = 'files'
      selectedFolderId.value = null
      syncUrl(true)
    }
    if (foldersRes.status === 'fulfilled') {
      await refreshFolders(foldersRes.value)
    } else {
      await refreshFolders()
    }
  } finally {
    bootstrapped.value = true
  }
  void refreshAdminStorage()
  if (user.value) {
    void syncActiveFromServer()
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
  lockedCount.value = 0
  activeView.value = 'files'
  selectedFolderId.value = null
  selectedSubfolderId.value = null
  syncUrl(true)
  clearAllOnLogout()
  await refreshFolders()
  await workspaceRef.value?.loadFiles(1)
}

function handleUploadEntries(entries: EnqueueUploadEntry[], folderId: number, folderName: string, subfolderId: number | null) {
  enqueueEntries(entries, folderId, folderName, subfolderId, user.value?.username || '当前用户')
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
  window.addEventListener('popstate', onPopState)
  void bootstrap()
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', onResize)
  window.removeEventListener('popstate', onPopState)
})
</script>

<style scoped>
.trans-shell {
  min-height: 100vh;
}
.trans-shell-top {
  position: fixed;
  top: 0;
  left: 0;
  right: 0;
  height: 56px;
  z-index: 90;
}
.trans-shell-body {
  padding-top: 56px;
  min-height: 100vh;
  box-sizing: border-box;
  display: flex;
}
.trans-shell-body--with-sidebar {
  padding-left: 250px;
}
.trans-shell-sidebar {
  position: fixed;
  top: 56px;
  left: 0;
  bottom: 0;
  width: 250px;
  z-index: 80;
}
.trans-shell-sidebar--mobile {
  z-index: 95;
  box-shadow: 0 10px 28px rgba(0, 0, 0, 0.2);
}
.trans-shell-backdrop {
  position: fixed;
  inset: 56px 0 0 0;
  background: rgba(0, 0, 0, 0.35);
  z-index: 94;
}
.trans-shell-content {
  flex: 1;
  min-width: 0;
  width: 100%;
}
.trans-main {
  width: 100%;
  max-width: 1440px;
  margin: 0 auto;
  padding: 18px 20px;
  box-sizing: border-box;
}
.trans-bootstrap-placeholder {
  width: 100%;
  min-height: calc(100vh - 96px);
}
</style>
