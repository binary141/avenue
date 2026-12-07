<template>
  <div class="app-page gap-5">
    <div class="flex items-center justify-between mb-4 w-full">
      <h1 class="text-center flex-1 text-2xl font-bold">Shared Links</h1>
    </div>

    <div v-if="!loading && (shares.length > 0 || folderShares.length > 0)" class="toolbar-controls flex items-center gap-2 mb-2 self-end" style="max-width: 1000px; width: 100%; justify-content: flex-end;">
      <select v-model="sortKey" class="sort-select">
        <option value="date">Date Created</option>
        <option value="name">Name</option>
      </select>
      <button
        type="button"
        class="sort-dir-button"
        :title="sortDir === 'asc' ? 'Ascending' : 'Descending'"
        @click="sortDir = sortDir === 'asc' ? 'desc' : 'asc'"
      >
        {{ sortDir === 'asc' ? '↑' : '↓' }}
      </button>
    </div>

    <div v-if="loading" class="flex flex-col items-center gap-3">
      <SpinnerView />
      <p>Loading shared links…</p>
    </div>

    <ErrorMessage :msg="error" @clear="error = ''" />

    <div v-if="!loading" class="w-full flex flex-col gap-6" style="max-width: 1000px;">
      <!-- Empty state -->
      <div v-if="shares.length === 0 && folderShares.length === 0" class="card text-center py-10 flex flex-col items-center gap-3">
        <span style="font-size: 2.5rem;">🔗</span>
        <p class="font-semibold">No active shared links</p>
        <p class="text-sm" style="color: var(--text-secondary);">
          Go to Drive and click 🔗 on any file or folder to share it.
        </p>
      </div>

      <!-- File shares -->
      <div v-if="shares.length > 0" class="flex flex-col gap-3">
        <h2 class="text-sm font-semibold uppercase tracking-wide" style="color: var(--text-secondary);">Files</h2>
        <div
          v-for="share in sortedShares"
          :key="share.token"
          class="card flex flex-row items-center gap-3 p-4"
        >
          <span style="font-size: 1.4rem; flex-shrink: 0;">📄</span>

          <span
            class="text-xs font-medium px-1.5 py-0.5 rounded shrink-0"
            :style="share.require_login
              ? 'background: #e8eaf6; color: #3A3F78;'
              : 'background: #e8f5e9; color: #2e7d32;'"
          >{{ share.require_login ? 'Internal' : 'Public' }}</span>

          <div class="flex-1 min-w-0">
            <p class="font-medium text-sm truncate">
              {{ share.file_name || '(deleted file)' }}
              <span v-if="share.has_password" title="Password protected">🔒</span>
            </p>
            <p class="font-mono text-xs truncate" style="color: var(--text-secondary);">
              {{ shareLinkURL(share.token) }}
            </p>
          </div>

          <div class="text-xs shrink-0 text-right" style="color: var(--text-secondary);">
            <p>Created {{ formatDate(share.created_at) }}</p>
            <p>{{ share.expires_at ? 'Expires ' + formatDate(share.expires_at) : 'Never expires' }}</p>
            <p>{{ share.last_accessed ? 'Last accessed ' + formatDate(share.last_accessed) : 'Never accessed' }}</p>
            <p>{{ share.download_count }}<template v-if="share.max_downloads"> of {{ share.max_downloads }}</template> {{ share.download_count === 1 ? 'download' : 'downloads' }}</p>
          </div>

          <AppButton
            @click="openEdit(share)"
            variant="secondary"
            size="sm"
            class="shrink-0"
          >
            Edit
          </AppButton>

          <AppButton
            @click="copyLink(share.token, 'file')"
            size="sm"
            class="shrink-0"
          >
            {{ copied[share.token] ? '✓ Copied' : 'Copy Link' }}
          </AppButton>

          <AppButton
            @click="revoke(share.token)"
            variant="danger-subtle"
            size="sm"
            class="shrink-0"
          >
            Revoke
          </AppButton>
        </div>
      </div>

      <!-- Folder shares -->
      <div v-if="folderShares.length > 0" class="flex flex-col gap-3">
        <h2 class="text-sm font-semibold uppercase tracking-wide" style="color: var(--text-secondary);">Folders</h2>
        <div
          v-for="share in sortedFolderShares"
          :key="share.token"
          class="card flex flex-row items-center gap-3 p-4"
        >
          <span style="font-size: 1.4rem; flex-shrink: 0;">📁</span>

          <span
            class="text-xs font-medium px-1.5 py-0.5 rounded shrink-0"
            :style="share.require_login
              ? 'background: #e8eaf6; color: #3A3F78;'
              : 'background: #e8f5e9; color: #2e7d32;'"
          >{{ share.require_login ? 'Internal' : 'Public' }}</span>

          <div class="flex-1 min-w-0">
            <p class="font-medium text-sm truncate">
              {{ share.folder_name || '(deleted folder)' }}
              <span v-if="share.has_password" title="Password protected">🔒</span>
            </p>
            <p class="font-mono text-xs truncate" style="color: var(--text-secondary);">
              {{ folderShareLinkURL(share.token) }}
            </p>
          </div>

          <div class="text-xs shrink-0 text-right" style="color: var(--text-secondary);">
            <p>Created {{ formatDate(share.created_at) }}</p>
            <p>{{ share.expires_at ? 'Expires ' + formatDate(share.expires_at) : 'Never expires' }}</p>
            <p>{{ share.last_accessed ? 'Last accessed ' + formatDate(share.last_accessed) : 'Never accessed' }}</p>
          </div>

          <AppButton
            @click="openFolderEdit(share)"
            variant="secondary"
            size="sm"
            class="shrink-0"
          >
            Edit
          </AppButton>

          <AppButton
            @click="copyLink(share.token, 'folder')"
            size="sm"
            class="shrink-0"
          >
            {{ copied[share.token] ? '✓ Copied' : 'Copy Link' }}
          </AppButton>

          <AppButton
            @click="revokeFolderShare(share.token)"
            variant="danger-subtle"
            size="sm"
            class="shrink-0"
          >
            Revoke
          </AppButton>
        </div>
      </div>

      <!-- Expired links -->
      <div v-if="expiredShares.length > 0 || expiredFolderShares.length > 0" class="flex flex-col gap-3">
        <h2 class="text-sm font-semibold uppercase tracking-wide" style="color: var(--text-secondary);">Expired</h2>

        <div
          v-for="share in sortedExpiredShares"
          :key="share.token"
          class="card flex flex-row items-center gap-3 p-4 opacity-60"
        >
          <span style="font-size: 1.4rem; flex-shrink: 0;">📄</span>

          <div class="flex-1 min-w-0">
            <p class="font-medium text-sm truncate">{{ share.file_name || '(deleted file)' }}</p>
            <p class="font-mono text-xs truncate" style="color: var(--text-secondary);">{{ shareLinkURL(share.token) }}</p>
          </div>

          <div class="text-xs shrink-0 text-right" style="color: var(--text-secondary);">
            <p>Created {{ formatDate(share.created_at) }}</p>
            <p>Expired {{ formatDate(share.expires_at!) }}</p>
            <p>{{ share.last_accessed ? 'Last accessed ' + formatDate(share.last_accessed) : 'Never accessed' }}</p>
          </div>

          <AppButton
            @click="revoke(share.token)"
            variant="danger-subtle"
            size="sm"
            class="shrink-0"
          >
            Delete
          </AppButton>
        </div>

        <div
          v-for="share in sortedExpiredFolderShares"
          :key="share.token"
          class="card flex flex-row items-center gap-3 p-4 opacity-60"
        >
          <span style="font-size: 1.4rem; flex-shrink: 0;">📁</span>

          <div class="flex-1 min-w-0">
            <p class="font-medium text-sm truncate">{{ share.folder_name || '(deleted folder)' }}</p>
            <p class="font-mono text-xs truncate" style="color: var(--text-secondary);">{{ folderShareLinkURL(share.token) }}</p>
          </div>

          <div class="text-xs shrink-0 text-right" style="color: var(--text-secondary);">
            <p>Created {{ formatDate(share.created_at) }}</p>
            <p>Expired {{ formatDate(share.expires_at!) }}</p>
            <p>{{ share.last_accessed ? 'Last accessed ' + formatDate(share.last_accessed) : 'Never accessed' }}</p>
          </div>

          <AppButton
            @click="revokeFolderShare(share.token)"
            variant="danger-subtle"
            size="sm"
            class="shrink-0"
          >
            Delete
          </AppButton>
        </div>
      </div>
    </div>

    <!-- Edit file link -->
    <AppModal :show="!!editingShare || !!editingFolderShare" width="460px" @close="closeEdit">
      <template #header>
        <h3 class="text-lg font-bold">Edit link for "{{ editingLinkName }}"</h3>
      </template>

      <div class="flex flex-col gap-4">
        <div>
          <label for="editExpiresAt" class="block text-xs font-medium mb-1" style="color: var(--text-secondary);">Expires (leave blank for no expiry)</label>
          <input id="editExpiresAt" v-model="editExpiresAt" type="datetime-local" class="w-full text-sm" />
        </div>

        <div v-if="editingShare">
          <label for="editMaxDownloads" class="block text-xs font-medium mb-1" style="color: var(--text-secondary);">Max downloads (leave blank for no limit)</label>
          <input id="editMaxDownloads" v-model="editMaxDownloads" type="number" min="1" step="1" class="w-full text-sm" />
        </div>

        <template v-if="editingFolderShare">
          <div class="flex items-center gap-2">
            <input id="editRequireLogin" v-model="editRequireLogin" type="checkbox" class="rounded" />
            <label for="editRequireLogin" class="text-sm select-none cursor-pointer">Require login to access</label>
          </div>

          <div class="flex items-center gap-2">
            <input id="editAllowUpload" v-model="editAllowUpload" type="checkbox" class="rounded" />
            <label for="editAllowUpload" class="text-sm select-none cursor-pointer">Allow uploads</label>
          </div>

          <div>
            <label for="editMaxFileMB" class="block text-xs font-medium mb-1" style="color: var(--text-secondary);">Max file size in MB (leave blank for the server default)</label>
            <input id="editMaxFileMB" v-model="editMaxFileMB" type="number" min="1" step="1" class="w-full text-sm" />
          </div>
        </template>

        <div class="flex items-center gap-2">
          <input id="editProtected" v-model="editProtected" type="checkbox" class="rounded" />
          <label for="editProtected" class="text-sm select-none cursor-pointer">Password protected</label>
        </div>

        <div v-if="editProtected">
          <label for="editPassword" class="block text-xs font-medium mb-1" style="color: var(--text-secondary);">
            {{ editingHasPassword ? 'New password (leave blank to keep the current one)' : 'Password (4–128 characters)' }}
          </label>
          <input
            id="editPassword"
            v-model="editPassword"
            type="password"
            autocomplete="new-password"
            maxlength="128"
            class="w-full text-sm"
          />
        </div>

        <ErrorMessage :msg="editError" @clear="editError = ''" />
      </div>

      <template #footer>
        <AppButton @click="closeEdit" variant="secondary" size="sm">Cancel</AppButton>
        <AppButton @click="saveEdit" :disabled="editSaving" size="sm">
          {{ editSaving ? 'Saving…' : 'Save' }}
        </AppButton>
      </template>
    </AppModal>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue';
import api from '@/utils/api';
import AppButton from './components/AppButton.vue';
import AppModal from './components/AppModal.vue';
import SpinnerView from './components/SpinnerView.vue';
import ErrorMessage from './components/ErrorMessage.vue';

interface ShareWithFile {
  token: string;
  file_id: string;
  file_name: string;
  expires_at: string | null;
  created_at: string;
  last_accessed: string | null;
  require_login: boolean;
  has_password: boolean;
  download_count: number;
  max_downloads: number;
}

interface FolderShareLink {
  token: string;
  folder_uuid: string;
  folder_name: string;
  expires_at: string | null;
  created_at: string;
  last_accessed: string | null;
  require_login: boolean;
  allow_upload: boolean;
  max_file_size: number;
  has_password: boolean;
}

const loading = ref(true);
const error = ref('');
const shares = ref<ShareWithFile[]>([]);
const folderShares = ref<FolderShareLink[]>([]);
const expiredShares = ref<ShareWithFile[]>([]);
const expiredFolderShares = ref<FolderShareLink[]>([]);
const copied = ref<Record<string, boolean>>({});
const sortKey = ref<'name' | 'date'>('date');
const sortDir = ref<'asc' | 'desc'>('desc');

// The link being edited is a file link (editingShare) or a folder link
// (editingFolderShare). Only one is set at a time.
const editingShare = ref<ShareWithFile | null>(null);
const editingFolderShare = ref<FolderShareLink | null>(null);
const editExpiresAt = ref('');
const editMaxDownloads = ref('');
const editProtected = ref(false);
const editPassword = ref('');
// Folder links only. Blank max size means the server default.
const editRequireLogin = ref(false);
const editAllowUpload = ref(false);
const editMaxFileMB = ref('');
const editError = ref('');
const editSaving = ref(false);

function sortByKey<T extends { created_at: string }>(list: T[], nameOf: (item: T) => string): T[] {
  const sorted = list.slice();
  sorted.sort((a, b) => {
    const cmp = sortKey.value === 'name'
      ? nameOf(a).localeCompare(nameOf(b))
      : new Date(a.created_at).getTime() - new Date(b.created_at).getTime();
    return cmp * (sortDir.value === 'asc' ? 1 : -1);
  });
  return sorted;
}

const sortedShares = computed(() => sortByKey(shares.value, s => s.file_name || ''));
const sortedFolderShares = computed(() => sortByKey(folderShares.value, s => s.folder_name || ''));
const sortedExpiredShares = computed(() => sortByKey(expiredShares.value, s => s.file_name || ''));
const sortedExpiredFolderShares = computed(() => sortByKey(expiredFolderShares.value, s => s.folder_name || ''));

const editingLinkName = computed(() => editingShare.value?.file_name ?? editingFolderShare.value?.folder_name ?? '');
const bytesPerMB = 1024 * 1024;

const editingHasPassword = computed(() => editingShare.value?.has_password ?? editingFolderShare.value?.has_password ?? false);

function shareLinkURL(token: string): string {
  return `${window.location.origin}/share/${token}`;
}

function folderShareLinkURL(token: string): string {
  return `${window.location.origin}/share/folder/${token}`;
}

function formatDate(iso: string): string {
  return new Date(iso).toLocaleString(undefined, { dateStyle: 'short', timeStyle: 'short' });
}

// toLocalInput formats an ISO time as a datetime-local value. That input has no
// seconds, so saveEdit compares against this to tell whether the expiry changed.
function toLocalInput(iso: string | null): string {
  if (!iso) return '';
  const d = new Date(iso);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function openEdit(share: ShareWithFile) {
  editingShare.value = share;
  editExpiresAt.value = toLocalInput(share.expires_at);
  editMaxDownloads.value = share.max_downloads ? String(share.max_downloads) : '';
  editProtected.value = share.has_password;
  editPassword.value = '';
  editError.value = '';
}

function openFolderEdit(share: FolderShareLink) {
  editingFolderShare.value = share;
  editExpiresAt.value = toLocalInput(share.expires_at);
  editProtected.value = share.has_password;
  editPassword.value = '';
  editRequireLogin.value = share.require_login;
  editAllowUpload.value = share.allow_upload;
  editMaxFileMB.value = share.max_file_size ? String(share.max_file_size / bytesPerMB) : '';
  editError.value = '';
}

function closeEdit() {
  editingShare.value = null;
  editingFolderShare.value = null;
  editMaxDownloads.value = '';
  editPassword.value = '';
  editMaxFileMB.value = '';
  editError.value = '';
}

async function saveEdit() {
  const fileShare = editingShare.value;
  const folderShare = editingFolderShare.value;
  const share = fileShare ?? folderShare;
  if (!share) return;

  if (folderShare && editMaxFileMB.value && !(Number(editMaxFileMB.value) > 0)) {
    editError.value = 'Max file size must be a positive number of MB';
    return;
  }

  if (editProtected.value && editPassword.value.length > 0 && editPassword.value.length < 4) {
    editError.value = 'Password must be at least 4 characters';
    return;
  }
  if (editProtected.value && !share.has_password && !editPassword.value) {
    editError.value = 'Enter a password to protect this link';
    return;
  }

  // An untouched expiry is sent back as stored, so seconds the input can't
  // show aren't dropped.
  const body: {
    expires_at?: string;
    max_downloads?: number;
    password?: string;
    clear_password?: boolean;
    require_login?: boolean;
    allow_upload?: boolean;
    max_file_size?: number;
  } = {};
  const expiryChanged = editExpiresAt.value !== toLocalInput(share.expires_at);
  if (!expiryChanged && share.expires_at) {
    body.expires_at = share.expires_at;
  } else if (expiryChanged && editExpiresAt.value) {
    body.expires_at = new Date(editExpiresAt.value).toISOString();
  }
  // Like the expiry, the download limit is sent in full: blank removes it.
  // Folder links have no download limit.
  if (fileShare && editMaxDownloads.value) {
    body.max_downloads = Number(editMaxDownloads.value);
  }
  if (!editProtected.value && share.has_password) {
    body.clear_password = true;
  } else if (editProtected.value && editPassword.value) {
    body.password = editPassword.value;
  }
  // The folder's access settings are sent in full, so a value the user left
  // unchanged is simply sent back.
  if (folderShare) {
    body.require_login = editRequireLogin.value;
    body.allow_upload = editAllowUpload.value;
    body.max_file_size = editMaxFileMB.value ? Math.round(Number(editMaxFileMB.value) * bytesPerMB) : 0;
  }

  const url = fileShare ? `v1/share/${share.token}` : `v1/share/folder/${share.token}`;
  editSaving.value = true;
  const response = await api({ url, method: 'PATCH', json: body });
  editSaving.value = false;

  if (!response.ok) {
    editError.value = response.body?.error || 'Failed to update link';
    return;
  }

  const hasPassword = body.clear_password ? false : body.password ? true : share.has_password;
  if (fileShare) {
    shares.value = shares.value.map(s =>
      s.token === share.token
        ? { ...s, expires_at: body.expires_at ?? null, max_downloads: body.max_downloads ?? 0, has_password: hasPassword }
        : s,
    );
  } else {
    folderShares.value = folderShares.value.map(s =>
      s.token === share.token
        ? {
            ...s,
            expires_at: body.expires_at ?? null,
            has_password: hasPassword,
            require_login: body.require_login ?? s.require_login,
            allow_upload: body.allow_upload ?? s.allow_upload,
            max_file_size: body.max_file_size ?? s.max_file_size,
          }
        : s,
    );
  }
  closeEdit();
}

async function loadShares() {
  loading.value = true;
  const [fileRes, folderRes, expiredFileRes, expiredFolderRes] = await Promise.all([
    api({ url: 'v1/shares', method: 'GET' }),
    api({ url: 'v1/folder-shares', method: 'GET' }),
    api({ url: 'v1/shares/expired', method: 'GET' }),
    api({ url: 'v1/folder-shares/expired', method: 'GET' }),
  ]);
  loading.value = false;
  if (fileRes.ok && Array.isArray(fileRes.body)) {
    shares.value = fileRes.body;
  } else {
    error.value = 'Failed to load file shares';
  }
  if (folderRes.ok && Array.isArray(folderRes.body)) {
    folderShares.value = folderRes.body;
  } else {
    error.value = error.value ? error.value + '; failed to load folder shares' : 'Failed to load folder shares';
  }
  if (expiredFileRes.ok && Array.isArray(expiredFileRes.body)) {
    expiredShares.value = expiredFileRes.body;
  }
  if (expiredFolderRes.ok && Array.isArray(expiredFolderRes.body)) {
    expiredFolderShares.value = expiredFolderRes.body;
  }
}

async function copyLink(token: string, type: 'file' | 'folder') {
  const url = type === 'folder' ? folderShareLinkURL(token) : shareLinkURL(token);
  await navigator.clipboard.writeText(url);
  copied.value = { ...copied.value, [token]: true };
  setTimeout(() => {
    copied.value = { ...copied.value, [token]: false };
  }, 2000);
}

async function revoke(token: string) {
  const response = await api({ url: `v1/share/${token}`, method: 'DELETE' });
  if (response.ok) {
    shares.value = shares.value.filter(s => s.token !== token);
    expiredShares.value = expiredShares.value.filter(s => s.token !== token);
  } else {
    error.value = 'Failed to revoke link';
  }
}

async function revokeFolderShare(token: string) {
  const response = await api({ url: `v1/share/folder/${token}`, method: 'DELETE' });
  if (response.ok) {
    folderShares.value = folderShares.value.filter(s => s.token !== token);
    expiredFolderShares.value = expiredFolderShares.value.filter(s => s.token !== token);
  } else {
    error.value = 'Failed to revoke folder share link';
  }
}

onMounted(loadShares);
</script>

<style scoped>
.sort-select {
  height: 36px;
  background-color: var(--gray-4);
  color: var(--text);
  border: none;
  border-radius: 6px;
  padding: 0 0.5rem;
  font-size: 0.85rem;
  cursor: pointer;
}

.sort-dir-button {
  height: 36px;
  width: 36px;
  background-color: var(--gray-4);
  color: var(--text);
  border-radius: 6px;
  cursor: pointer;
}

.sort-dir-button:hover {
  background-color: var(--gray-5);
}
</style>
