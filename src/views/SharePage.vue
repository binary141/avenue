<template>
  <div class="min-h-screen flex items-center justify-center p-6" style="background: var(--gray, #2C2B2B);">
    <div class="bg-white rounded-lg shadow-lg w-full max-w-md p-8">

      <!-- Loading -->
      <div v-if="loading" class="flex flex-col items-center gap-3 text-gray-500">
        <svg class="animate-spin h-8 w-8 text-blue-600" xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24">
          <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4"/>
          <path class="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8v8z"/>
        </svg>
        <p>Loading…</p>
      </div>

      <!-- Login required -->
      <div v-else-if="loginRequired" class="text-center">
        <p class="text-4xl mb-3">🔐</p>
        <h1 class="text-xl font-bold text-gray-800 mb-2">Login required</h1>
        <p class="text-gray-500 text-sm mb-5">You need to be logged in to access this shared file.</p>
        <a :href="`/login?redirect=${encodeURIComponent(route.fullPath)}`" class="inline-block px-4 py-2 rounded font-semibold text-white" style="background: #3A3F78;">
          Go to login
        </a>
      </div>

      <!-- Error / expired -->
      <div v-else-if="notFound" class="text-center">
        <p class="text-4xl mb-3">🔒</p>
        <h1 class="text-xl font-bold text-gray-800 mb-2">Link not found</h1>
        <p class="text-gray-500 text-sm">This share link doesn't exist or has expired.</p>
      </div>

      <!-- Password required -->
      <form v-else-if="passwordRequired" class="flex flex-col gap-4 text-center" @submit.prevent="submitPassword">
        <p class="text-4xl">🔒</p>
        <h1 class="text-xl font-bold text-gray-800">Password required</h1>
        <p class="text-gray-500 text-sm">Enter the password the sender gave you to access this file.</p>
        <input
          v-model="passwordInput"
          type="password"
          autocomplete="off"
          maxlength="128"
          required
          aria-label="Link password"
          class="w-full border rounded px-3 py-2 text-sm"
        />
        <p v-if="passwordError" class="text-sm text-red-600">{{ passwordError }}</p>
        <button
          type="submit"
          :disabled="checkingPassword"
          class="px-4 py-2 rounded font-semibold text-white disabled:opacity-60"
          style="background: #3A3F78;"
        >
          {{ checkingPassword ? 'Checking…' : 'Unlock' }}
        </button>
      </form>

      <!-- File info -->
      <div v-else-if="meta" class="flex flex-col gap-5">
        <div class="flex items-center gap-3">
          <span class="text-4xl">📄</span>
          <div class="min-w-0">
            <h1 class="text-lg font-bold text-gray-800 break-words">{{ meta.file_name }}</h1>
            <p class="text-sm text-gray-500">{{ formatFileSize(meta.file_size) }} &middot; {{ meta.mime_type }}</p>
          </div>
        </div>

        <div v-if="meta.expires_at" class="text-xs text-gray-400">
          Expires {{ formatExpiry(meta.expires_at) }}
        </div>

        <!-- A header can't be sent with a plain link, so a protected file is fetched and saved from memory. -->
        <button
          v-if="password"
          type="button"
          @click="downloadProtected"
          :disabled="downloading"
          class="block w-full text-center px-4 py-3 rounded font-semibold text-white disabled:opacity-60"
          style="background: #3A3F78;"
        >
          {{ downloading ? 'Downloading…' : '⬇️ Download' }}
        </button>
        <a
          v-else
          :href="downloadURL"
          class="block text-center px-4 py-3 rounded font-semibold text-white"
          style="background: #3A3F78;"
        >
          ⬇️ Download
        </a>
        <p v-if="downloadError" class="text-sm text-red-600 text-center">{{ downloadError }}</p>
      </div>

    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue';
import { useRoute } from 'vue-router';

interface ShareMeta {
  file_name: string;
  file_size: number;
  mime_type: string;
  expires_at: string | null;
  token: string;
}

// Matches sdk.ShareLinkHeaderPassword on the server.
const SHARE_PASSWORD_HEADER = 'X-Share-Password';

const route = useRoute();
const token = route.params.token as string;
const loading = ref(true);
const notFound = ref(false);
const loginRequired = ref(false);
const passwordRequired = ref(false);
const passwordInput = ref('');
const passwordError = ref('');
const checkingPassword = ref(false);
// The password that opened the link. Empty when the link has none.
const password = ref('');
const downloading = ref(false);
const downloadError = ref('');
const meta = ref<ShareMeta | null>(null);

const apiRoot = (import.meta.env.VITE_APP_API_URL || '').replace(/\/$/, '');

const downloadURL = computed(() => `${apiRoot}/api/share/${token}/download`);

function shareHeaders(pw: string): HeadersInit {
  return pw ? { [SHARE_PASSWORD_HEADER]: pw } : {};
}

function formatFileSize(bytes: number): string {
  if (bytes === 0) return '0 B';
  const k = 1024;
  const sizes = ['B', 'KB', 'MB', 'GB'];
  const i = Math.floor(Math.log(bytes) / Math.log(k));
  return Math.round((bytes / Math.pow(k, i)) * 100) / 100 + ' ' + sizes[i];
}

function formatExpiry(iso: string): string {
  return new Date(iso).toLocaleString();
}

// loadMeta fetches the link's metadata and returns the HTTP status. It sets
// meta only on success.
async function loadMeta(pw: string): Promise<number> {
  const res = await fetch(`${apiRoot}/api/share/${token}`, {
    credentials: 'include',
    headers: shareHeaders(pw),
  });
  if (res.ok) {
    meta.value = await res.json();
  }
  return res.status;
}

function handleMetaStatus(status: number, submitted: boolean) {
  passwordRequired.value = false;
  if (status === 401) {
    loginRequired.value = true;
  } else if (status === 403) {
    passwordRequired.value = true;
    if (submitted) passwordError.value = 'Incorrect password.';
  } else if (status === 429) {
    passwordRequired.value = true;
    passwordError.value = 'Too many attempts. Try again later.';
  } else if (status < 200 || status >= 300) {
    notFound.value = true;
  }
}

async function submitPassword() {
  const pw = passwordInput.value;
  checkingPassword.value = true;
  passwordError.value = '';
  try {
    const status = await loadMeta(pw);
    if (status === 200) {
      password.value = pw;
      passwordInput.value = '';
    }
    handleMetaStatus(status, true);
  } catch {
    notFound.value = true;
  } finally {
    checkingPassword.value = false;
  }
}

async function downloadProtected() {
  downloading.value = true;
  downloadError.value = '';
  try {
    const res = await fetch(downloadURL.value, {
      credentials: 'include',
      headers: shareHeaders(password.value),
    });
    if (!res.ok) {
      downloadError.value = res.status === 429
        ? 'Too many attempts. Try again later.'
        : 'Download failed. The link may have expired or been revoked.';
      return;
    }
    const url = URL.createObjectURL(await res.blob());
    const a = document.createElement('a');
    a.href = url;
    a.download = meta.value?.file_name ?? '';
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch {
    downloadError.value = 'Download failed. Check your connection and try again.';
  } finally {
    downloading.value = false;
  }
}

onMounted(async () => {
  try {
    handleMetaStatus(await loadMeta(''), false);
  } catch {
    notFound.value = true;
  } finally {
    loading.value = false;
  }
});
</script>
