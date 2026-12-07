<template>
  <div class="app-page gap-5">
    <div class="flex items-center justify-between mb-4 w-full">
      <h1 class="text-2xl font-bold">Audit Log</h1>
    </div>

    <!-- Filters -->
    <div class="flex flex-wrap items-end gap-3 w-full">
      <div class="audit-filter">
        <label for="auditType" class="block text-sm font-medium mb-1">Event type</label>
        <select id="auditType" v-model="filterType" class="input">
          <option value="">All types</option>
          <option v-for="t in eventTypes" :key="t" :value="t">{{ t }}</option>
        </select>
      </div>

      <div class="audit-filter">
        <label for="auditUser" class="block text-sm font-medium mb-1">User</label>
        <select id="auditUser" v-model="filterUserId" class="input">
          <option :value="0">All users</option>
          <option v-for="u in users" :key="u.id" :value="u.id">{{ u.email }}</option>
        </select>
      </div>

      <AppButton
        v-if="filterType !== '' || filterUserId !== 0"
        variant="secondary"
        size="sm"
        @click="clearFilters"
      >
        Clear filters
      </AppButton>
    </div>

    <ErrorMessage :msg="error" @clear="error = ''" />

    <div v-if="loading" class="flex flex-col items-center gap-3">
      <SpinnerView />
      <p>Loading audit events…</p>
    </div>

    <div v-else class="audit-table-scroll">
      <table class="audit-table min-w-full rounded-lg overflow-hidden">
        <colgroup>
          <col style="width: 17%" />
          <col style="width: 23%" />
          <col style="width: 22%" />
          <col style="width: 38%" />
        </colgroup>
        <thead class="audit-table-head">
          <tr>
            <th class="px-4 py-2 text-left">Type</th>
            <th class="px-4 py-2 text-left">User</th>
            <th class="px-4 py-2 text-left">Time</th>
            <th class="px-4 py-2 text-left">Body</th>
          </tr>
        </thead>

        <tbody>
          <tr v-for="event in events" :key="event.id" class="audit-table-row">
            <td class="px-4 py-2 audit-cell font-mono text-sm">{{ event.type }}</td>
            <td class="px-4 py-2 audit-cell" :title="userLabel(event)">{{ userLabel(event) }}</td>
            <td class="px-4 py-2 audit-cell">{{ formatTime(event.occurredAt) }}</td>
            <td class="px-4 py-2">
              <code v-if="hasBody(event)" class="audit-body">{{ JSON.stringify(event.body) }}</code>
              <span v-else class="opacity-60">—</span>
            </td>
          </tr>

          <tr v-if="events.length === 0">
            <td colspan="4" class="px-4 py-6 text-center opacity-60">
              No events match these filters.
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div class="flex flex-row items-center justify-center gap-3 pagination-controls">
      <AppButton
        variant="secondary"
        size="sm"
        :disabled="loading || pageCursors.length <= 1"
        @click="previousPage"
      >
        Previous
      </AppButton>

      <AppButton
        variant="secondary"
        size="sm"
        :disabled="loading || nextCursor === ''"
        @click="nextPage"
      >
        Next
      </AppButton>
    </div>
  </div>
</template>

<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import AppButton from './components/AppButton.vue'
import ErrorMessage from './components/ErrorMessage.vue'
import SpinnerView from './components/SpinnerView.vue'
import { useUsersStore } from '@/stores/users'
import type { User } from '@/types/users'
import type { AuditEvent, ListAuditEventsResponse } from '@/types/audit'
import api from '@/utils/api'

// Matches the server's default page size, which the request sends explicitly so
// the table and the paging can't disagree.
const PAGE_SIZE = 25

const usersStore = useUsersStore()

const eventTypes = ref<string[]>([])
const users = ref<User[]>([])

const filterType = ref('')
const filterUserId = ref(0)

const events = ref<AuditEvent[]>([])
const nextCursor = ref('')
const loading = ref(false)
const error = ref('')

// The cursor each visited page was fetched with. The first page has no cursor,
// so the list starts with ''. Previous pops an entry; Next pushes the cursor
// the server returned.
const pageCursors = ref<string[]>([''])

// Responses can arrive out of order when filters change quickly, so only the
// most recent request is allowed to update the table.
let latestRequest = 0

onMounted(async () => {
  await Promise.all([loadEventTypes(), loadUsers()])
  await fetchPage()
})

// Any filter change starts over at the newest events.
watch([filterType, filterUserId], () => {
  pageCursors.value = ['']
  fetchPage()
})

async function loadEventTypes() {
  const res = await api({ url: 'v1/audit/event-types' })
  if (res.ok) {
    eventTypes.value = res.body
  } else {
    error.value = res.body?.error ?? 'Failed to load event types.'
  }
}

async function loadUsers() {
  const res = await usersStore.getUsers()
  if (res.ok) {
    users.value = res.body
  }
}

async function fetchPage() {
  const request = ++latestRequest
  loading.value = true
  error.value = ''

  const query = new URLSearchParams({ limit: String(PAGE_SIZE) })
  const before = pageCursors.value[pageCursors.value.length - 1] ?? ''
  if (before !== '') query.set('before', before)
  if (filterType.value !== '') query.set('type', filterType.value)
  if (filterUserId.value !== 0) query.set('userId', String(filterUserId.value))

  const res = await api({ url: `v1/audit/events?${query.toString()}` })
  if (request !== latestRequest) return

  loading.value = false
  if (res.ok) {
    const body = res.body as ListAuditEventsResponse
    events.value = body.events ?? []
    nextCursor.value = body.nextCursor ?? ''
  } else {
    events.value = []
    nextCursor.value = ''
    error.value = res.body?.error ?? 'Failed to load audit events.'
  }
}

function nextPage() {
  pageCursors.value.push(nextCursor.value)
  fetchPage()
}

function previousPage() {
  pageCursors.value.pop()
  fetchPage()
}

function clearFilters() {
  filterType.value = ''
  filterUserId.value = 0
}

function userLabel(event: AuditEvent): string {
  if (event.userId === 0) return 'Anonymous'
  return event.userEmail || `User #${event.userId}`
}

function hasBody(event: AuditEvent): boolean {
  return Object.keys(event.body ?? {}).length > 0
}

function formatTime(iso: string): string {
  return new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'medium' })
}
</script>

<style scoped>
.audit-filter {
  min-width: 14rem;
}

.audit-table-scroll {
  width: 100%;
  max-width: 100%;
  overflow-x: auto;
}

.audit-table {
  border: 1px solid var(--gray-4);
  width: 100%;
  table-layout: fixed;
}

.audit-cell {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.audit-table-head {
  background-color: var(--gray-2);
  border-bottom: 1px solid var(--gray-4);
}

.audit-table-row {
  border-bottom: 1px solid var(--gray-4);
}

.audit-table-row:nth-child(odd) {
  background-color: var(--gray-2);
}

.audit-body {
  display: block;
  max-height: 6rem;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
  font-size: 0.75rem;
}
</style>
