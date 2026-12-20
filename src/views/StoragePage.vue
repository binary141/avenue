<template>
  <div class="app-page gap-5">
    <h1 class="text-2xl font-bold">Storage</h1>

    <ErrorMessage :msg="error" @clear="error = ''" />

    <div v-if="loading" class="flex flex-col items-center gap-3">
      <SpinnerView />
    </div>

    <div v-else-if="storage" class="storage-grid">
      <!-- Usage against the quota -->
      <section class="card storage-card">
        <h2 class="storage-heading">Usage</h2>
        <p class="storage-hero">
          {{ formatBytes(totalBytes) }}
          <span class="storage-hero-sub">
            {{ storage.quota > 0 ? `of ${formatBytes(storage.quota)}` : 'used · no quota' }}
          </span>
        </p>
        <!-- With no quota there is nothing to measure against. -->
        <FileUsageBar v-if="storage.quota > 0" :used="totalBytes" :quota="storage.quota" />
        <p class="storage-note">
          {{ storage.active.fileCount }} {{ plural(storage.active.fileCount, 'file') }} in your drive.
          <template v-if="storage.trash.fileCount > 0">
            {{ formatBytes(storage.trash.bytes) }} is in the
            <RouterLink to="/trash" class="storage-link">trash</RouterLink>
            and still counts until it's emptied.
          </template>
        </p>
      </section>

      <!-- By file type -->
      <section class="card storage-card">
        <h2 class="storage-heading">By type</h2>
        <p v-if="storage.active.bytes === 0" class="storage-empty">No files yet.</p>
        <template v-else>
          <div class="segmented-bar" role="img" :aria-label="categorySummary">
            <div
              v-for="cat in visibleCategories"
              :key="cat.key"
              class="segment"
              :class="{ 'segment--dimmed': hoveredCategory && hoveredCategory !== cat.key }"
              :style="{ flexGrow: cat.bytes, background: cat.color }"
              @mouseenter="hoveredCategory = cat.key"
              @mouseleave="hoveredCategory = null"
            />
          </div>

          <!-- The legend doubles as the table view: every value is written out. -->
          <table class="storage-table">
            <thead>
              <tr>
                <th>Type</th>
                <th class="num">Files</th>
                <th class="num">Size</th>
                <th class="num">Share</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="cat in visibleCategories"
                :key="cat.key"
                :class="{ 'row--hovered': hoveredCategory === cat.key }"
                @mouseenter="hoveredCategory = cat.key"
                @mouseleave="hoveredCategory = null"
              >
                <td class="truncate-cell" :title="cat.extensions.join(', ')">
                  <span class="swatch" :style="{ background: cat.color }" />
                  {{ cat.label }}
                  <span v-if="cat.extensions.length" class="storage-muted">{{ cat.extensions.join(', ') }}</span>
                </td>
                <td class="num">{{ cat.fileCount }}</td>
                <td class="num">{{ formatBytes(cat.bytes) }}</td>
                <td class="num">{{ formatShare(cat.bytes, storage.active.bytes) }}</td>
              </tr>
            </tbody>
          </table>
        </template>
      </section>

      <!-- By root folder -->
      <section class="card storage-card">
        <h2 class="storage-heading">By folder</h2>
        <p v-if="folderRows.length === 0" class="storage-empty">No files yet.</p>
        <ul v-else class="folder-bars">
          <li v-for="row in folderRows" :key="row.key" class="folder-bar-row">
            <component
              :is="row.folderId !== null ? 'button' : 'span'"
              class="folder-bar-label"
              :class="{ 'folder-bar-label--link': row.folderId !== null }"
              :title="row.label"
              @click="row.folderId !== null && openFolder(row.folderId)"
            >
              {{ row.label }}
            </component>
            <div class="folder-bar-track">
              <div class="folder-bar-fill" :style="{ width: barWidth(row.bytes) }" />
            </div>
            <span class="folder-bar-value">
              {{ formatBytes(row.bytes) }}
              <span class="storage-muted">· {{ row.fileCount }} {{ plural(row.fileCount, 'file') }}</span>
            </span>
          </li>
        </ul>
      </section>

      <!-- Largest files -->
      <section class="card storage-card">
        <h2 class="storage-heading">Largest files</h2>
        <p v-if="storage.largestFiles.length === 0" class="storage-empty">No files yet.</p>
        <table v-else class="storage-table">
          <thead>
            <tr>
              <th>Name</th>
              <th>Folder</th>
              <th class="num">Size</th>
              <th class="num">Uploaded</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="file in storage.largestFiles" :key="file.uuid">
              <td class="truncate-cell" :title="file.name">{{ file.name }}</td>
              <td class="truncate-cell" :title="file.folder_name || 'Drive'">
                <button class="storage-link" @click="openFolder(file.parent || '')">
                  {{ file.folder_name || 'Drive' }}
                </button>
              </td>
              <td class="num">{{ formatBytes(file.file_size) }}</td>
              <td class="num">{{ formatDate(file.created_at) }}</td>
            </tr>
          </tbody>
        </table>
      </section>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import api from '@/utils/api'
import FileUsageBar from '@/components/FileUsageBar.vue'
import ErrorMessage from './components/ErrorMessage.vue'
import SpinnerView from './components/SpinnerView.vue'
import type { StorageSummary } from '@/types/storage'

const router = useRouter()
const loading = ref(true)
const error = ref('')
const storage = ref<StorageSummary | null>(null)
const hoveredCategory = ref<string | null>(null)

// Categories in a fixed order, each with a fixed slot of the categorical
// palette (validated on the card surface, --gray-2), so a category keeps its
// color whichever others are present. "Other" is a neutral gray, not a hue.
const CATEGORIES = [
  { key: 'image', label: 'Images', color: '#338ced', extensions: ['jpg', 'jpeg', 'png', 'gif', 'webp', 'svg', 'bmp', 'heic', 'heif', 'tif', 'tiff', 'raw', 'ico'] },
  { key: 'video', label: 'Video', color: '#e76624', extensions: ['mp4', 'mov', 'avi', 'mkv', 'webm', 'm4v', 'wmv', 'flv'] },
  { key: 'audio', label: 'Audio', color: '#00a888', extensions: ['mp3', 'wav', 'flac', 'ogg', 'm4a', 'aac', 'opus', 'wma'] },
  { key: 'document', label: 'Documents', color: '#d28e05', extensions: ['pdf', 'doc', 'docx', 'txt', 'md', 'rtf', 'odt', 'xls', 'xlsx', 'csv', 'ods', 'ppt', 'pptx', 'odp', 'epub'] },
  { key: 'archive', label: 'Archives', color: '#e24d8b', extensions: ['zip', 'tar', 'gz', 'tgz', 'rar', '7z', 'bz2', 'xz', 'zst', 'iso'] },
  { key: 'code', label: 'Code', color: '#0aac23', extensions: ['js', 'ts', 'py', 'go', 'java', 'c', 'cpp', 'h', 'rs', 'rb', 'php', 'json', 'html', 'css', 'vue', 'sh', 'sql', 'yaml', 'yml', 'xml'] },
] as const
const OTHER = { key: 'other', label: 'Other', color: '#7d7f8c' }

const categoryByExtension = new Map<string, string>(
  CATEGORIES.flatMap(c => c.extensions.map(ext => [ext, c.key] as [string, string])),
)

interface CategoryUsage {
  key: string
  label: string
  color: string
  fileCount: number
  bytes: number
  extensions: string[]
}

// Trashed files still count against the quota, so usage includes them.
const totalBytes = computed(() => (storage.value ? storage.value.active.bytes + storage.value.trash.bytes : 0))

// Groups the server's per-extension totals into categories. The server lists
// only the largest extensions, so whatever they don't cover is "Other".
const visibleCategories = computed<CategoryUsage[]>(() => {
  const s = storage.value
  if (!s) return []

  const usage = new Map<string, CategoryUsage>()
  for (const c of [...CATEGORIES, OTHER]) {
    usage.set(c.key, { key: c.key, label: c.label, color: c.color, fileCount: 0, bytes: 0, extensions: [] })
  }

  let listedFiles = 0
  let listedBytes = 0
  for (const t of s.byType) {
    const cat = usage.get(categoryByExtension.get(t.extension) ?? OTHER.key)
    if (!cat) continue
    cat.fileCount += t.fileCount
    cat.bytes += t.bytes
    if (cat.key !== OTHER.key) cat.extensions.push(t.extension)
    listedFiles += t.fileCount
    listedBytes += t.bytes
  }

  const other = usage.get(OTHER.key)
  if (other) {
    other.fileCount += s.active.fileCount - listedFiles
    other.bytes += s.active.bytes - listedBytes
  }

  // A category with nothing in it draws no segment and no legend row.
  return Array.from(usage.values()).filter(c => c.bytes > 0 || c.fileCount > 0)
})

const categorySummary = computed(() =>
  visibleCategories.value
    .map(c => `${c.label} ${formatShare(c.bytes, storage.value?.active.bytes ?? 0)}`)
    .join(', '),
)

interface FolderRow {
  key: string
  label: string
  // The folder to open on click: '' is the drive root, null is not a folder.
  folderId: string | null
  fileCount: number
  bytes: number
}

const folderRows = computed<FolderRow[]>(() => {
  const s = storage.value
  if (!s) return []

  const rows: FolderRow[] = s.byFolder.map(f => ({
    key: f.folderId, label: f.name, folderId: f.folderId, fileCount: f.fileCount, bytes: f.bytes,
  }))
  if (s.rootFiles.fileCount > 0) {
    rows.push({ key: 'root', label: 'Files in Drive', folderId: '', fileCount: s.rootFiles.fileCount, bytes: s.rootFiles.bytes })
  }

  // The server lists only the largest folders; the rest are summed here.
  const listedFiles = rows.reduce((n, r) => n + r.fileCount, 0)
  const listedBytes = rows.reduce((n, r) => n + r.bytes, 0)
  if (s.active.fileCount > listedFiles) {
    rows.push({ key: 'other', label: 'Other folders', folderId: null, fileCount: s.active.fileCount - listedFiles, bytes: s.active.bytes - listedBytes })
  }

  return rows.sort((a, b) => b.bytes - a.bytes)
})

// Bars are scaled to the largest row, so the biggest folder fills the track.
function barWidth(bytes: number): string {
  const max = folderRows.value[0]?.bytes ?? 0
  if (max === 0) return '0%'
  return `${(bytes / max) * 100}%`
}

function openFolder(folderId: string) {
  router.push({ path: '/', query: folderId ? { folderId } : {} })
}

function plural(n: number, word: string): string {
  return n === 1 ? word : `${word}s`
}

function formatBytes(bytes: number): string {
  if (bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)))
  return `${Math.round((bytes / Math.pow(1024, i)) * 10) / 10} ${units[i]}`
}

function formatShare(part: number, whole: number): string {
  if (whole === 0) return '0%'
  const pct = (part / whole) * 100
  return pct > 0 && pct < 1 ? '<1%' : `${Math.round(pct)}%`
}

function formatDate(iso: string): string {
  return new Date(iso).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })
}

onMounted(async () => {
  const response = await api({ url: 'v1/storage', method: 'GET' })
  loading.value = false
  if (!response.ok) {
    error.value = response.body?.error || 'Failed to load storage usage'
    return
  }
  storage.value = response.body as StorageSummary
})
</script>

<style scoped>
.storage-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(420px, 1fr));
  gap: var(--space-4);
  width: 100%;
}

.storage-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
}

.storage-heading {
  font-size: 1rem;
  font-weight: 600;
}

.storage-hero {
  font-size: 1.75rem;
  font-weight: 600;
}

.storage-hero-sub,
.storage-note,
.storage-muted,
.storage-empty {
  color: var(--text-secondary);
  font-size: 0.85rem;
  font-weight: 400;
}

.storage-link {
  color: var(--accent);
  padding: 0;
  font-size: inherit;
  cursor: pointer;
}

.storage-link:hover {
  color: var(--accent-hover);
  text-decoration: underline;
}

/* Segmented bar: one whole split into parts, 2px surface gaps between them. */
.segmented-bar {
  display: flex;
  gap: 2px;
  height: 12px;
}

.segment {
  flex-basis: 0;
  min-width: 3px;
  border-radius: 4px;
  transition: opacity 0.15s;
}

.segment--dimmed {
  opacity: 0.35;
}

.swatch {
  display: inline-block;
  width: 10px;
  height: 10px;
  border-radius: 3px;
  margin-right: 6px;
}

.storage-table {
  width: 100%;
  font-size: 0.875rem;
  border-collapse: collapse;
  table-layout: fixed;
}

.storage-table th {
  text-align: left;
  font-weight: 500;
  color: var(--text-secondary);
  padding: 4px 6px;
  border-bottom: 1px solid var(--gray-4);
}

.storage-table td {
  padding: 6px;
  border-bottom: 1px solid var(--gray-3);
}

.storage-table .num {
  text-align: right;
  width: 5.5rem;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.storage-table tr.row--hovered td {
  background-color: var(--gray-3);
}

.truncate-cell {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.folder-bars {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  list-style: none;
  padding: 0;
  margin: 0;
}

.folder-bar-row {
  display: grid;
  grid-template-columns: minmax(0, 9rem) 1fr auto;
  align-items: center;
  gap: var(--space-3);
  font-size: 0.875rem;
}

.folder-bar-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  text-align: left;
  padding: 0;
  font-size: inherit;
  color: var(--text);
}

.folder-bar-label--link {
  cursor: pointer;
}

.folder-bar-label--link:hover {
  color: var(--accent-hover);
  text-decoration: underline;
}

.folder-bar-track {
  height: 8px;
}

.folder-bar-fill {
  height: 100%;
  min-width: 2px;
  background: #338ced;
  border-radius: 0 4px 4px 0;
}

.folder-bar-value {
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

@media (max-width: 860px) {
  .storage-grid {
    grid-template-columns: 1fr;
  }
}
</style>
