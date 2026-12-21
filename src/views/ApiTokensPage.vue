<template>
  <div class="app-page gap-5">
    <div class="flex items-center justify-between mb-4 w-full">
      <h1 class="text-center flex-1 text-2xl font-bold">API Tokens</h1>
      <AppButton @click="openCreateModal">Create Token</AppButton>
    </div>

    <div v-if="loading" class="flex flex-col items-center gap-3">
      <SpinnerView />
      <p>Loading tokens…</p>
    </div>

    <ErrorMessage :msg="error" @clear="error = ''" />
    <SuccessMessage :msg="successMsg" @clear="successMsg = ''" />

    <div v-if="!loading" class="w-full flex flex-col gap-6" style="max-width: 1000px;">
      <p class="text-sm" style="color: var(--text-secondary);">
        Tokens let scripts and the CLI use your account. Send one as <code>Authorization: Token &lt;token&gt;</code>.
        A token can do anything you can, except manage tokens, sessions, or your password.
        Changing your password revokes all of your tokens.
      </p>

      <!-- Shown once, right after creating a token -->
      <div v-if="newToken" class="card new-token flex flex-col gap-2 p-4">
        <p class="font-medium text-sm">
          Copy your new token "{{ newToken.name }}" now. You won't be able to see it again.
        </p>
        <div class="flex items-center gap-2">
          <code class="token-value flex-1 font-mono text-xs">{{ newToken.token }}</code>
          <AppButton size="sm" class="shrink-0" @click="copyNewToken">{{ copied ? '✓ Copied' : 'Copy' }}</AppButton>
          <AppButton size="sm" variant="secondary" class="shrink-0" @click="newToken = null">Done</AppButton>
        </div>
      </div>

      <p v-if="tokens.length === 0" class="text-sm text-center" style="color: var(--text-secondary);">
        You have no API tokens.
      </p>

      <div class="flex flex-col gap-3">
        <div v-for="token in tokens" :key="token.id" class="card flex flex-row items-center gap-3 p-4">
          <span style="font-size: 1.4rem; flex-shrink: 0;">🔑</span>

          <div class="flex-1 min-w-0">
            <p class="font-medium text-sm truncate">
              {{ token.name }}
              <span v-if="isExpired(token)" class="expired-badge">Expired</span>
            </p>
            <p class="font-mono text-xs truncate" style="color: var(--text-secondary);">{{ token.prefix }}…</p>
          </div>

          <div class="text-xs shrink-0 text-right" style="color: var(--text-secondary);">
            <p>Created {{ formatDate(token.createdAt) }}</p>
            <p>{{ token.expiresAt ? `Expires ${formatDate(token.expiresAt)}` : 'Never expires' }}</p>
            <p>
              {{ token.lastUsedAt ? `Last used ${formatDate(token.lastUsedAt)}` : 'Never used' }}
              <span v-if="token.lastUsedIp" class="font-mono">· {{ token.lastUsedIp }}</span>
            </p>
          </div>

          <AppButton variant="danger-subtle" size="sm" class="shrink-0" @click="revoke(token)">Revoke</AppButton>
        </div>
      </div>
    </div>

    <AppModal :show="creating" title="Create API Token" width="24rem" @close="creating = false">
      <form class="flex flex-col gap-4" @submit.prevent="createToken">
        <div>
          <label for="tokenName" class="block text-sm font-medium mb-1">Name</label>
          <input id="tokenName" ref="nameInputRef" v-model="newName" type="text" maxlength="64" placeholder="e.g. backup script" />
        </div>
        <div>
          <label for="tokenExpiry" class="block text-sm font-medium mb-1">Expires</label>
          <select id="tokenExpiry" v-model="newExpiryDays" class="expiry-select">
            <option v-for="opt in EXPIRY_OPTIONS" :key="opt.days" :value="opt.days">{{ opt.label }}</option>
          </select>
        </div>
      </form>

      <template #footer>
        <AppButton variant="secondary" size="sm" @click="creating = false">Cancel</AppButton>
        <AppButton size="sm" :disabled="!newName.trim() || submitting" @click="createToken">
          {{ submitting ? 'Creating…' : 'Create' }}
        </AppButton>
      </template>
    </AppModal>
  </div>
</template>

<script setup lang="ts">
import { nextTick, onMounted, ref } from 'vue';
import api from '@/utils/api';
import AppButton from './components/AppButton.vue';
import AppModal from './components/AppModal.vue';
import SpinnerView from './components/SpinnerView.vue';
import ErrorMessage from './components/ErrorMessage.vue';
import SuccessMessage from './components/SuccessMessage.vue';
import { confirm } from '@/composables/confirm';
import type { APIToken, CreatedAPIToken } from '@/types/apiToken';

// 0 means the token never expires.
const EXPIRY_OPTIONS = [
  { days: 30, label: '30 days' },
  { days: 90, label: '90 days' },
  { days: 365, label: '1 year' },
  { days: 0, label: 'Never' },
] as const;
const DAY_MS = 24 * 60 * 60 * 1000;

const loading = ref(true);
const error = ref('');
const successMsg = ref('');
const tokens = ref<APIToken[]>([]);

const creating = ref(false);
const submitting = ref(false);
const newName = ref('');
const newExpiryDays = ref<number>(90);
const nameInputRef = ref<HTMLInputElement | null>(null);
const newToken = ref<CreatedAPIToken | null>(null);
const copied = ref(false);

function formatDate(iso: string): string {
  return new Date(iso).toLocaleString(undefined, { dateStyle: 'short', timeStyle: 'short' });
}

function isExpired(token: APIToken): boolean {
  return token.expiresAt !== null && new Date(token.expiresAt).getTime() <= Date.now();
}

async function loadTokens() {
  loading.value = true;
  const response = await api({ url: 'v1/user/tokens', method: 'GET' });
  loading.value = false;
  if (response.ok && Array.isArray(response.body)) {
    tokens.value = response.body;
  } else {
    error.value = response.body?.error || 'Failed to load API tokens';
  }
}

async function openCreateModal() {
  newName.value = '';
  newExpiryDays.value = 90;
  creating.value = true;
  await nextTick();
  nameInputRef.value?.focus();
}

async function createToken() {
  const name = newName.value.trim();
  if (!name || submitting.value) return;

  const json: { name: string; expiresAt?: string } = { name };
  if (newExpiryDays.value > 0) {
    json.expiresAt = new Date(Date.now() + newExpiryDays.value * DAY_MS).toISOString();
  }

  submitting.value = true;
  const response = await api({ url: 'v1/user/tokens', method: 'POST', json });
  submitting.value = false;

  if (!response.ok) {
    error.value = response.body?.error || 'Failed to create API token';
    return;
  }

  const created = response.body as CreatedAPIToken;
  newToken.value = created;
  copied.value = false;
  // The list entry leaves the token out, as the list endpoint does.
  tokens.value.unshift({
    id: created.id,
    name: created.name,
    prefix: created.prefix,
    createdAt: created.createdAt,
    expiresAt: created.expiresAt,
    lastUsedAt: created.lastUsedAt,
    lastUsedIp: created.lastUsedIp,
  });
  creating.value = false;
}

async function copyNewToken() {
  if (!newToken.value) return;
  await navigator.clipboard.writeText(newToken.value.token);
  copied.value = true;
}

async function revoke(token: APIToken) {
  const ok = await confirm({
    title: 'Revoke token?',
    message: `Anything using "${token.name}" will stop working immediately.`,
    confirmLabel: 'Revoke',
    danger: true,
  });
  if (!ok) return;

  const response = await api({ url: `v1/user/tokens/${token.id}`, method: 'DELETE' });
  if (!response.ok) {
    error.value = response.body?.error || 'Failed to revoke API token';
    return;
  }
  tokens.value = tokens.value.filter(t => t.id !== token.id);
  if (newToken.value?.id === token.id) newToken.value = null;
  successMsg.value = `Revoked "${token.name}"`;
}

onMounted(loadTokens);
</script>

<style scoped>
.new-token {
  box-shadow: inset 0 0 0 1px var(--success);
}

.token-value {
  background-color: var(--gray-4);
  padding: 8px 10px;
  border-radius: 6px;
  word-break: break-all;
  user-select: all;
}

.expired-badge {
  margin-left: 6px;
  font-size: 0.7rem;
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 4px;
  background-color: var(--danger-bg);
  color: var(--danger);
}

.expiry-select {
  width: 100%;
  height: 53px;
  background-color: var(--gray-4);
  color: var(--text);
  border-radius: 6px;
  padding: var(--space-2);
  font-size: 16px;
}
</style>
