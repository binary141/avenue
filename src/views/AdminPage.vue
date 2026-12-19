<template>
  <div class="app-page gap-5">
    <!-- Header -->
    <div class="flex items-center justify-between mb-4 w-full">
      <h1 class="text-2xl font-bold">Admin</h1>

      <AppButton
        v-if="!showDeleted"
        @click="openCreateModal"
      >
        Create User
      </AppButton>
    </div>

    <!-- Active and deleted users are separate lists -->
    <div class="flex gap-2">
      <AppButton
        size="sm"
        :variant="showDeleted ? 'secondary' : 'primary'"
        @click="setView(false)"
      >
        Users
      </AppButton>
      <AppButton
        size="sm"
        :variant="showDeleted ? 'primary' : 'secondary'"
        @click="setView(true)"
      >
        Deleted users
      </AppButton>
    </div>

    <ErrorMessage :msg="listError" @clear="listError = ''" />
    <SuccessMessage :msg="listSuccess" @clear="listSuccess = ''" />

    <!-- Users Table -->
    <div class="admin-table-scroll">
      <table class="admin-table min-w-full rounded-lg overflow-hidden">
        <colgroup>
          <col v-for="(width, index) in columnWidths" :key="index" :style="{ width }" />
        </colgroup>
        <thead class="admin-table-head">
          <tr>
            <th class="px-4 py-2 text-left sortable-header" @click="toggleSort('id')">ID{{ sortIndicator('id') }}</th>
            <th class="px-4 py-2 text-left sortable-header" @click="toggleSort('firstName')">First Name{{ sortIndicator('firstName') }}</th>
            <th class="px-4 py-2 text-left sortable-header" @click="toggleSort('lastName')">Last Name{{ sortIndicator('lastName') }}</th>
            <th class="px-4 py-2 text-left sortable-header" @click="toggleSort('email')">Email{{ sortIndicator('email') }}</th>
            <th class="px-4 py-2 text-left">Admin</th>
            <th class="px-4 py-2 text-left sortable-header" @click="toggleSort('spaceUsed')">Storage Used{{ sortIndicator('spaceUsed') }}</th>
            <th class="px-4 py-2 text-left sortable-header" @click="toggleSort('quota')">Quota{{ sortIndicator('quota') }}</th>
            <th v-if="showDeleted" class="px-4 py-2 text-left">Deleted</th>
            <th class="px-4 py-2 text-left">Actions</th>
          </tr>
        </thead>

        <tbody>
          <tr
            v-for="user in sortedUsersList"
            :key="user.id"
            class="admin-table-row"
          >
            <td class="px-4 py-2 admin-table-cell">{{ user.id }}</td>
            <td class="px-4 py-2 admin-table-cell" :title="user.firstName ?? undefined">{{ user.firstName }}</td>
            <td class="px-4 py-2 admin-table-cell" :title="user.lastName ?? undefined">{{ user.lastName }}</td>
            <td class="px-4 py-2 admin-table-cell" :title="user.email">{{ user.email }}</td>
            <td class="px-4 py-2 admin-table-cell">
              <span
                v-if="user.isAdmin"
                class="px-2 py-1 text-xs rounded bg-green-600 text-white"
              >
                Admin
              </span>
              <span v-else class="opacity-60 text-sm">User</span>
              <span
                v-if="!user.canLogin"
                class="ml-2 px-2 py-1 text-xs rounded bg-red-600 text-white"
              >
                Sign-in disabled
              </span>
            </td>
            <td class="px-4 py-2 admin-table-cell">
              {{ formatBytes(user.spaceUsed) }}
            </td>
            <td class="px-4 py-2 admin-table-cell">
              {{ formatQuota(user.quota) }}
            </td>
            <td v-if="showDeleted" class="px-4 py-2 admin-table-cell">
              {{ formatDeletedAt(user.deletedAt) }}
            </td>
            <td class="px-4 py-2 admin-table-cell">
              <div v-if="showDeleted" class="flex gap-2">
                <AppButton
                  variant="secondary"
                  size="sm"
                  @click="restoreUser(user)"
                >
                  Restore
                </AppButton>
                <AppButton
                  variant="danger"
                  size="sm"
                  @click="purgeUser(user)"
                >
                  Delete now
                </AppButton>
              </div>
              <div v-else class="flex gap-2">
                <AppButton
                  variant="secondary"
                  size="sm"
                  @click="() => { emit('close-menu'); openEditModal(user) }"
                >
                  Edit
                </AppButton>
                <AppButton
                  v-if="user.id !== usersStore.userData.data.id"
                  variant="danger"
                  size="sm"
                  @click="deleteUser(user)"
                >
                  Delete
                </AppButton>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- User Modal (Create + Edit) -->
    <AppModal
      :show="showModal"
      :title="modalMode === 'create' ? 'Create User' : 'Edit User'"
      width="24rem"
      @close="closeModal"
    >
        <form @submit.prevent="submitUser" class="space-y-4">
          <div>
            <label class="block text-sm font-medium mb-1">First Name</label>
            <input v-model="form.firstName" type="text" class="input" :required="modalMode === 'create'" />
          </div>

          <div>
            <label class="block text-sm font-medium mb-1">Last Name</label>
            <input v-model="form.lastName" type="text" class="input" :required="modalMode === 'create'" />
          </div>

          <div>
            <label class="block text-sm font-medium mb-1">Email</label>
            <input
              v-model="form.email"
              type="email"
              autocomplete="new-email"
              class="input"
              required
            />
          </div>

          <!-- Admin Checkbox -->
          <div class="flex items-center gap-2">
            <input
              id="isAdmin"
              type="checkbox"
              v-model="form.isAdmin"
              class="admin-checkbox h-4 w-4 rounded"
            />
            <label for="isAdmin" class="text-sm font-medium">
              Administrator
            </label>
          </div>

          <!-- Sign-in: a disabled account can't log in and its open sessions end -->
          <div v-if="modalMode === 'edit'" class="flex items-center gap-2">
            <input
              id="canLogin"
              type="checkbox"
              v-model="form.canLogin"
              :disabled="editingUserId === usersStore.userData.data.id"
              class="admin-checkbox h-4 w-4 rounded"
            />
            <label for="canLogin" class="text-sm font-medium">
              Can sign in
            </label>
          </div>

          <!-- Quota -->
          <div>
            <label class="block text-sm font-medium mb-1">
              Storage Quota
            </label>

            <div class="flex gap-2">
              <input
                v-model.number="form.quotaValue"
                type="number"
                min="0"
                class="input flex-1"
                placeholder="0 = Unlimited"
              />

              <select v-model="form.quotaUnit" class="w-24 quota-unit-select">
                <option value="MiB">MiB</option>
                <option value="GiB">GiB</option>
              </select>
            </div>

            <p class="text-xs opacity-60 mt-1">
              Set to 0 for unlimited
            </p>
          </div>

          <!-- Send invite email (create only) -->
          <div v-if="modalMode === 'create'" class="flex items-center gap-2">
            <input
              id="sendEmail"
              type="checkbox"
              v-model="form.sendEmail"
              class="admin-checkbox h-4 w-4 rounded"
            />
            <label for="sendEmail" class="text-sm font-medium">
              Send invite email to set password
            </label>
          </div>

          <!-- Password -->
          <div v-if="modalMode === 'edit' || !form.sendEmail">
            <label class="block text-sm font-medium mb-1">
              Password
              <span v-if="modalMode === 'edit'" class="text-xs opacity-60">
                (leave blank to keep unchanged)
              </span>
            </label>
            <div class="relative">
              <input
                v-model="form.password"
                :type="showPassword ? 'text' : 'password'"
                class="input"
                autocomplete="new-password"
                :required="modalMode === 'create'"
              />
              <button
                type="button"
                @click="showPassword = !showPassword"
                class="absolute right-2 top-1/2 -translate-y-1/2 text-gray-400"
              >
                <span v-if="showPassword" class="text-2xl">🐵</span>
                <span v-else class="text-2xl">🙈</span>
              </button>
            </div>
          </div>

          <div v-if="modalMode === 'edit'">
            <ErrorMessage :msg="resetEmailError" @clear="resetEmailError = ''" />
            <SuccessMessage :msg="resetEmailSuccess" @clear="resetEmailSuccess = ''" />
            <AppButton
              type="button"
              :disabled="sendingResetEmail"
              variant="secondary"
              size="sm"
              class="w-full"
              @click="sendResetEmail"
            >
              {{ sendingResetEmail ? 'Sending…' : 'Send Password Reset Email' }}
            </AppButton>
          </div>

          <ErrorMessage :msg="error" @clear="error = ''" />

          <div class="flex justify-end gap-3 pt-4">
            <AppButton
              type="button"
              variant="secondary"
              size="sm"
              @click="closeModal"
            >
              Cancel
            </AppButton>

            <AppButton
              type="submit"
              size="sm"
            >
              Save
            </AppButton>
          </div>
        </form>
    </AppModal>

    <footer class="mt-auto pt-6 text-sm opacity-60">
      Avenue {{ appVersion }}
    </footer>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref, reactive, computed } from 'vue'
import AppButton from './components/AppButton.vue'
import AppModal from './components/AppModal.vue'
import { useUsersStore } from '@/stores/users'
import ErrorMessage from './components/ErrorMessage.vue'
import SuccessMessage from './components/SuccessMessage.vue'
import type { User } from '@/types/users'
import api from '@/utils/api'
import { confirm } from '@/composables/confirm'

// How long a deleted account waits before it's purged. Matches
// userPurgeRetention in sweeper/user_sweeper.go.
const ACCOUNT_RETENTION_DAYS = 14

// Undefined under `npm run dev`, where the Docker build arg isn't set.
const appVersion = import.meta.env.VITE_APP_VERSION || 'dev'

const usersStore = useUsersStore()
const emit = defineEmits(['close-menu'])

const usersList = ref<User[]>([])
const showDeleted = ref(false)
const listError = ref('')
const listSuccess = ref('')
const showModal = ref(false)
const modalMode = ref<'create' | 'edit'>('create')
const editingUserId = ref<number | null>(null)
const error = ref<string>('')
const showPassword = ref(false)
const sendingResetEmail = ref(false)
const resetEmailError = ref('')
const resetEmailSuccess = ref('')

type SortableUserColumn = 'id' | 'firstName' | 'lastName' | 'email' | 'spaceUsed' | 'quota'
const sortColumn = ref<SortableUserColumn>('id')
const sortDir = ref<'asc' | 'desc'>('asc')

function toggleSort(column: SortableUserColumn) {
  if (sortColumn.value === column) {
    sortDir.value = sortDir.value === 'asc' ? 'desc' : 'asc'
  } else {
    sortColumn.value = column
    sortDir.value = 'asc'
  }
}

function sortIndicator(column: SortableUserColumn) {
  if (sortColumn.value !== column) return ''
  return sortDir.value === 'asc' ? ' ↑' : ' ↓'
}

// Column widths in percent. The deleted view has one more column, so the
// others shrink to keep the table within its width.
const columnWidths = computed(() =>
  showDeleted.value
    ? ['5%', '9%', '9%', '15%', '7%', '12%', '9%', '12%', '22%']
    : ['6%', '11%', '11%', '21%', '8%', '12%', '12%', '19%']
)

const sortedUsersList = computed(() => {
  const list = usersList.value.slice()
  const dir = sortDir.value === 'asc' ? 1 : -1

  list.sort((a, b) => {
    const column = sortColumn.value
    if (column === 'firstName' || column === 'lastName' || column === 'email') {
      return (a[column] || '').localeCompare(b[column] || '') * dir
    }
    return ((a[column] as number) - (b[column] as number)) * dir
  })

  return list
})

interface UserForm {
  firstName: string
  lastName: string
  email: string
  password: string
  isAdmin: boolean
  canLogin: boolean
  quotaValue: number
  quotaUnit: 'MiB' | 'GiB'
  sendEmail: boolean
}

const form = reactive<UserForm>({
  firstName: '',
  lastName: '',
  email: '',
  password: '',
  isAdmin: false,
  canLogin: true,
  quotaValue: 0,
  quotaUnit: 'GiB',
  sendEmail: false,
})

onMounted(fetchUsers)

/* ---------------- Helpers ---------------- */

function formatQuota(bytes?: number) {
  if (!bytes || bytes <= 0) return 'Unlimited'

  return formatBytes(bytes)
}

function formatDeletedAt(iso: string | null) {
  if (!iso) return ''
  return new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
}

function formatBytes(bytes?: number) {
  if (!bytes || bytes <= 0) return '0 MiB'

  const gib = 1024 ** 3
  const mib = 1024 ** 2

  return bytes >= gib
    ? `${(bytes / gib).toFixed(2)} GiB`
    : `${(bytes / mib).toFixed(2)} MiB`
}

function quotaToBytes() {
  if (!form.quotaValue || form.quotaValue <= 0) return 0
  return Math.floor(
    form.quotaValue *
      (form.quotaUnit === 'GiB' ? 1024 ** 3 : 1024 ** 2)
  )
}

/* ---------------- Actions ---------------- */

function openCreateModal() {
  modalMode.value = 'create'
  editingUserId.value = null
  resetForm()
  showModal.value = true
}

function openEditModal(user: User) {
  modalMode.value = 'edit'
  editingUserId.value = user.id

  form.firstName = user.firstName ?? ''
  form.lastName = user.lastName ?? ''
  form.email = user.email
  form.isAdmin = user.isAdmin
  form.canLogin = user.canLogin
  form.password = ''

  if (user.quota && user.quota > 0) {
    if (user.quota >= 1024 ** 3) {
      form.quotaUnit = 'GiB'
      form.quotaValue = +(user.quota / 1024 ** 3).toFixed(2)
    } else {
      form.quotaUnit = 'MiB'
      form.quotaValue = +(user.quota / 1024 ** 2).toFixed(2)
    }
  } else {
    form.quotaValue = 0
    form.quotaUnit = 'GiB'
  }

  showModal.value = true
}

function closeModal() {
  showModal.value = false
  showPassword.value = false
  resetEmailError.value = ''
  resetEmailSuccess.value = ''
}

function setView(deleted: boolean) {
  showDeleted.value = deleted
  listError.value = ''
  listSuccess.value = ''
  fetchUsers()
}

async function deleteUser(user: User) {
  const ok = await confirm({
    title: 'Delete user',
    message: `Delete ${user.email}? All of their files and folders will be deleted. The account can be restored from the Deleted users list for ${ACCOUNT_RETENTION_DAYS} days, after which it and its files are removed permanently.`,
    confirmLabel: 'Delete user',
    danger: true,
  })
  if (!ok) return

  listError.value = ''
  const res = await usersStore.deleteUser(user.id)
  if (!res.ok) {
    listError.value = res.body?.error ?? 'Failed to delete user.'
    return
  }
  await fetchUsers()
}

async function restoreUser(user: User) {
  listError.value = ''
  listSuccess.value = ''
  const res = await usersStore.restoreUser(user.id)
  if (!res.ok) {
    listError.value = res.body?.error ?? 'Failed to restore user.'
    return
  }
  await fetchUsers()
}

async function purgeUser(user: User) {
  const ok = await confirm({
    title: 'Delete user now',
    message: `Permanently delete ${user.email} now? Their files and folders will be removed right away and can't be recovered. This starts in the background and the account drops off this list when it finishes.`,
    confirmLabel: 'Delete now',
    danger: true,
  })
  if (!ok) return

  listError.value = ''
  listSuccess.value = ''
  const res = await usersStore.purgeUser(user.id)
  if (!res.ok) {
    listError.value = res.body?.error ?? 'Failed to delete user.'
    return
  }
  listSuccess.value = `Deleting ${user.email} in the background. Reopen this list to see when it's done.`
}

async function sendResetEmail() {
  if (editingUserId.value === null) return
  resetEmailError.value = ''
  resetEmailSuccess.value = ''
  sendingResetEmail.value = true

  const res = await api({
    url: `v1/user/${editingUserId.value}/send-reset-email`,
    method: 'POST',
  })

  sendingResetEmail.value = false

  if (res.ok || res.status === 204) {
    resetEmailSuccess.value = 'Password reset email sent.'
  } else {
    resetEmailError.value = res.body?.error ?? 'Failed to send reset email.'
  }
}

/* ---------------- API ---------------- */

async function submitUser() {
  if (modalMode.value === 'create') {
    const res = await usersStore.createUser({
      email: form.email,
      firstName: form.firstName,
      lastName: form.lastName,
      isAdmin: form.isAdmin,
      quota: quotaToBytes(),
      sendEmail: form.sendEmail,
      ...(form.sendEmail ? {} : { password: form.password }),
    })
    if (!res.ok) {
      error.value = res.body?.error ?? 'Failed to create user'
      return
    }
  } else if (editingUserId.value !== null) {
    const req = {
      id: editingUserId.value,
      firstName: form.firstName,
      lastName: form.lastName,
      email: form.email,
      isAdmin: form.isAdmin,
      canLogin: form.canLogin,
      quota: quotaToBytes(),
      ...(form.password ? { password: form.password } : {}),
    }

    const res = await usersStore.updateUser(req)
    if (!res.ok) {
      error.value = res.body.error
      return
    }
  }

  await fetchUsers()
  closeModal()
}

async function fetchUsers() {
  const res = showDeleted.value
    ? await usersStore.getDeletedUsers()
    : await usersStore.getUsers()
  if (!res.ok) return
  usersList.value = res.body
}

function resetForm() {
  form.firstName = ''
  form.lastName = ''
  form.email = ''
  form.password = ''
  form.isAdmin = false
  form.canLogin = true
  form.quotaValue = 0
  form.quotaUnit = 'GiB'
  form.sendEmail = false
}
</script>

<style scoped>
.admin-table-scroll {
  width: 100%;
  max-width: 100%;
  overflow-x: auto;
}

.admin-table {
  border: 1px solid var(--gray-4);
  width: 100%;
  table-layout: fixed;
}

.admin-table-cell {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.admin-table-head {
  background-color: var(--gray-2);
  border-bottom: 1px solid var(--gray-4);
}

.admin-table-row {
  border-bottom: 1px solid var(--gray-4);
}

.admin-table-row:nth-child(odd) {
  background-color: var(--gray-2);
}

.sortable-header {
  cursor: pointer;
  user-select: none;
  white-space: nowrap;
}

.sortable-header:hover {
  background-color: var(--gray-4);
}

.admin-checkbox {
  accent-color: var(--primary-active);
}

.input {
  width: 100%;
  background-color: var(--gray-4);
  color: var(--text);
  border: none;
  border-radius: 6px;
  padding: 0.5rem 0.75rem;
}

.quota-unit-select {
  background-color: var(--gray-4);
  color: var(--text);
  border: none;
  border-radius: 6px;
  padding: 8px;
  height: auto;
}
</style>

