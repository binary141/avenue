<template>
  <div class="app-page gap-5">
    <div class="flex items-center justify-between mb-4 w-full">
      <h1 class="text-center flex-1 text-2xl font-bold">{{ pageTitle }}</h1>

      <AppButton
        v-if="canEdit"
        @click="() => { openCreateFolderModal(); $emit('close-menu')}"
      >
        Create Folder
      </AppButton>
    </div>

    <!-- Name modal: shared by Create Folder, Rename File, and Rename Folder -->
    <AppModal :show="!!nameModalMode" :title="nameModalTitle" width="24rem" @close="closeNameModal">
      <label class="block text-sm font-medium mb-1 share-modal-subtext">{{ nameModalLabel }}</label>
      <input
        ref="nameInputRef"
        v-model="nameModalValue"
        type="text"
        class="w-full name-input"
        @keyup.enter="confirmNameModal"
      />
      <ErrorMessage :msg="nameModalError" @clear="nameModalError = ''" />

      <template #footer>
        <AppButton variant="secondary" size="sm" @click="closeNameModal">Cancel</AppButton>
        <AppButton type="submit" size="sm" @click="confirmNameModal">{{ nameModalConfirmLabel }}</AppButton>
      </template>
    </AppModal>

    <FileUploader
      v-if="canEdit"
      :parent="currentFolderId"
      @file-uploaded="handleFileUploaded"
      @upload="refreshCurrentList"
      @error="handleUploadError"
      :multiple=true
      :maxSize="isOwner ? maxFileSize : serverMax"
      :chunkSize=uploadChunkSize
      :disabled="serverMax === 0 || (isOwner && usersStore.userData.data.quota !== 0 && usersStore.userData.data.spaceUsed >= usersStore.userData.data.quota)"
    >
      <template #aside>
        <FileUsageBar
          v-if="isOwner"
          :used="usersStore.userData.data.spaceUsed"
          :quota="usersStore.userData.data.quota"
        />
      </template>
    </FileUploader>

    <!-- Bulk Actions -->
    <div
      v-if="hasSelection"
      class="bulk-actions-bar flex items-center gap-3 mb-4 p-3 rounded"
    >
      <span class="text-sm share-modal-subtext">
        Selected:
        {{ selectedFolders.size }} folders,
        {{ selectedFiles.size }} files
      </span>

      <AppButton
        v-if="isOwner"
        size="sm"
        :disabled="selectedFiles.size === 0 && selectedFolders.size === 0"
        @click="openBulkMoveModal"
      >
        Move
      </AppButton>

      <AppButton
        size="sm"
        :disabled="!canDownloadSelection"
        :title="downloadDisabledReason"
        @click="downloadSelectedFiles"
      >
        Download
      </AppButton>

      <AppButton v-if="canEdit" variant="danger" size="sm" @click="bulkDelete">
        Delete
      </AppButton>

      <AppButton variant="secondary" size="sm" @click="clearSelection">
        Clear
      </AppButton>
    </div>

    <div v-if="loading" class="flex flex-col align-center content-center gap-3">
      <SpinnerView />
      <p>Loading folder contents...</p>
    </div>

    <ErrorMessage :msg=error @clear="error = ''"/>

    <div class="breadcrumb-bar w-full">
      <BreadCrumbs :breadcrumbs=breadcrumbs :accepts-drop="isOwner" @drop-items="moveDraggedItems" />
    </div>

    <div class="toolbar flex items-center justify-between gap-3 w-full flex-wrap">
      <label
        v-if="!loading && filteredItems.length > 0"
        class="flex items-center gap-2 text-sm select-none cursor-pointer"
        style="color: var(--text-secondary);"
      >
        <input type="checkbox" :checked="allSelected" @change="toggleSelectAll" />
        Select all
      </label>

      <p
        v-if="!loading && !isSearchActive && totalItemsCount > 0"
        class="item-count-label text-sm"
        style="color: var(--text-secondary);"
      >
        Showing {{ currentPageCount }} of {{ totalItemsCount }} items
      </p>

      <!-- ml-auto keeps the controls right-aligned when "Select all" and the count are hidden. -->
      <div class="toolbar-controls ml-auto flex items-center gap-2">
        <div class="search-input-wrap">
          <input
            v-model="searchQuery"
            type="text"
            :placeholder="searchScope === 'drive' ? 'Search your drive…' : 'Search this folder…'"
            class="search-input"
          />
          <button
            v-if="isSearchActive"
            type="button"
            class="search-clear-button"
            title="Clear search"
            @click="clearSearch"
          >
            ✕
          </button>
        </div>
        <AppButton
          size="sm"
          :variant="showSearchFilters || hasSearchFilters ? 'primary' : 'secondary'"
          @click="showSearchFilters = !showSearchFilters"
        >
          Filters{{ activeFilterCount ? ` (${activeFilterCount})` : '' }}
        </AppButton>
      </div>
    </div>

    <!-- Search filters -->
    <div v-if="showSearchFilters" class="search-filters flex flex-wrap items-center gap-3 w-full">
      <label v-if="isOwner" class="search-filter">
        <span>Where</span>
        <select v-model="searchScope">
          <option value="drive">All of my drive</option>
          <option value="folder">This folder and subfolders</option>
        </select>
      </label>
      <label class="search-filter">
        <span>Type</span>
        <select v-model="searchCategory">
          <option value="">Any type</option>
          <option v-for="cat in FILE_CATEGORIES" :key="cat.key" :value="cat.key">{{ cat.label }}</option>
        </select>
      </label>
      <label class="search-filter">
        <span>Size</span>
        <select v-model="searchSize">
          <option v-for="(opt, key) in SIZE_FILTERS" :key="key" :value="key">{{ opt.label }}</option>
        </select>
      </label>
      <label class="search-filter">
        <span>Uploaded</span>
        <select v-model="searchDate">
          <option v-for="(opt, key) in DATE_FILTERS" :key="key" :value="key">{{ opt.label }}</option>
        </select>
      </label>
    </div>

    <div v-if="!loading" class="folder-contents flex flex-col gap-4">
      <!-- Items -->
      <div v-if="filteredItems.length > 0" class="items-section">
        <div class="items-header flex flex-row items-center gap-3 p-3">
          <span class="row-checkbox-spacer"></span>
          <span class="col-header col-name sortable-header" @click="toggleSort('name')">Name{{ sortIndicator('name') }}</span>
          <span class="col-header col-size sortable-header" @click="toggleSort('size')">Size{{ sortIndicator('size') }}</span>
          <span class="col-header col-modified sortable-header" @click="toggleSort('date')">Modified{{ sortIndicator('date') }}</span>
          <span class="row-actions-spacer"></span>
        </div>
        <div class="items-list flex flex-col gap-2">
          <div
            v-for="(item, index) in filteredItems"
            :key="item.type + '-' + item.uuid"
            class="card flex flex-row items-center gap-3 p-3"
            :class="[item.type === 'folder' ? 'folder-item' : 'file-item', {
              'item--selected': isItemSelected(item),
              'item--menu-open': openMenuId === item.type + '-' + item.uuid,
              'item--dragging': isItemDragged(item),
              'item--drop-target': dropTargetFolderId === item.uuid && item.type === 'folder',
            }]"
            :draggable="isOwner"
            @contextmenu.prevent="openRowMenuAt(item.type + '-' + item.uuid, $event)"
            @dragstart="onItemDragStart(item, $event)"
            @dragend="onItemDragEnd"
            @dragover="onFolderDragOver(item, $event)"
            @dragleave="onFolderDragLeave(item)"
            @drop="onFolderDrop(item, $event)"
          >
            <!-- Checkbox -->
            <input
              type="checkbox"
              class="row-checkbox"
              :checked="isItemSelected(item)"
              @click.stop="onItemCheckboxClick(item, index, $event)"
            />

            <!-- Folder row -->
            <template v-if="item.type === 'folder'">
              <span
                class="folder-info flex-1 flex items-center gap-2 cursor-pointer min-w-0"
                @click="changeFolder(item.uuid)"
              >
                <span class="folder-icon">📁</span>
                <span class="folder-name">{{ item.name }}</span>
                <span v-if="sharedFolderCounts[item.uuid]" class="shared-badge" title="Shared">
                  🔗 {{ sharedFolderCounts[item.uuid] }}
                </span>
              </span>
              <span class="file-size">—</span>
              <span class="file-modified">{{ formatModifiedDate(item.created_at) }}</span>

              <!-- Actions -->
              <span class="row-actions flex items-center gap-1" :class="{ 'row-actions--menu-open': openMenuId === 'folder-' + item.uuid }">
                <span class="icon-btn" title="Download">
                  <a @click.stop :href="getFolderDownloadURL(item.uuid)">⬇️</a>
                </span>

                <span v-if="canEdit" class="row-menu-wrap">
                  <span class="icon-btn" title="More" @click.stop="toggleRowMenu('folder-' + item.uuid)">⋮</span>
                  <div v-if="openMenuId === 'folder-' + item.uuid" class="row-menu" :style="rowMenuStyle" @click.stop>
                    <button class="row-menu-item" @click="openFolderEditModal(item); openMenuId = null">Rename</button>
                    <button v-if="isOwner" class="row-menu-item" @click="openUserShareModal(item); openMenuId = null">Share with people…</button>
                    <button v-if="isOwner && folderSharingEnabled" class="row-menu-item" @click="openFolderShareModal(item); openMenuId = null">Share via link…</button>
                    <button v-if="isOwner" class="row-menu-item" @click="openMoveModal(item); openMenuId = null">Move to…</button>
                    <button class="row-menu-item row-menu-item--danger" @click="deleteFolder(item.uuid, item.name); openMenuId = null">Delete</button>
                  </div>
                </span>
              </span>
            </template>

            <!-- File row -->
            <template v-else>
              <img
                v-if="isImageFile(item)"
                :src="getDownloadURL(item.uuid)"
                class="file-thumb cursor-pointer"
                alt=""
                @click.stop="openFileViewer(item)"
              />
              <span v-else class="file-icon-badge cursor-pointer" @click.stop="openFileViewer(item)">
                <svg viewBox="0 0 24 24" class="file-icon-svg">
                  <path d="M5 3a1 1 0 0 0-1 1v16a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1V8l-6-6H5z" fill="var(--gray-4)" stroke="var(--gray-5)" stroke-width="1"/>
                  <path d="M14 2v5a1 1 0 0 0 1 1h5" fill="none" stroke="var(--gray-5)" stroke-width="1"/>
                  <rect x="1.5" y="15" width="19" height="7" rx="1.5" :fill="fileBadgeColor(item)"/>
                  <text x="11" y="20.3" font-size="6.2" font-weight="700" fill="#fff" text-anchor="middle" font-family="Inter, sans-serif">{{ fileBadgeLabel(item) }}</text>
                </svg>
              </span>

              <span class="file-name cursor-pointer flex-1 min-w-0" :title="item.name" @click.stop="openFileViewer(item)">
                {{ item.name }}
                <span v-if="sharedFileCounts[item.uuid]" class="shared-badge" title="Shared">🔗 {{ sharedFileCounts[item.uuid] }}</span>
                <button
                  v-if="item.folder_name !== undefined && item.parent !== currentFolderId"
                  type="button"
                  class="result-location"
                  :title="`Open ${item.folder_name || 'Drive'}`"
                  @click.stop="changeFolder(item.parent || '')"
                >
                  in {{ item.folder_name || 'Drive' }}
                </button>
              </span>
              <span class="file-size">{{ formatFileSize(item.file_size) }}</span>
              <span class="file-modified">{{ formatModifiedDate(item.created_at) }}</span>

              <span class="row-actions flex items-center gap-1" :class="{ 'row-actions--menu-open': openMenuId === 'file-' + item.uuid }">
                <span class="icon-btn" title="Download">
                  <a @click.stop :href="getDownloadURL(item.uuid)" :download="item.name">⬇️</a>
                </span>

                <span v-if="canEdit" class="row-menu-wrap">
                  <span class="icon-btn" title="More" @click.stop="toggleRowMenu('file-' + item.uuid)">⋮</span>
                  <div v-if="openMenuId === 'file-' + item.uuid" class="row-menu" :style="rowMenuStyle" @click.stop>
                    <button class="row-menu-item" @click="openFileEditModal(item); openMenuId = null">Rename</button>
                    <button v-if="isOwner" class="row-menu-item" @click="openMoveModal(item); openMenuId = null">Move to…</button>
                    <button v-if="isOwner" class="row-menu-item" @click="openUserShareModal(item); openMenuId = null">Share with people…</button>
                    <button v-if="isOwner && fileSharingEnabled" class="row-menu-item" @click="openShareModal(item); openMenuId = null">Share via link…</button>
                    <button class="row-menu-item row-menu-item--danger" @click="deleteFile(item.uuid, item.name); openMenuId = null">Delete</button>
                  </div>
                </span>
              </span>
            </template>
          </div>
        </div>
      </div>

      <!-- Empty State -->
      <div v-if="!loading && !isSearchActive && items.length === 0" class="empty-state">
        <span class="empty-state-icon">🗂️</span>
        <p class="empty-state-title">This folder is empty</p>
        <p v-if="canEdit" class="empty-state-hint">Drag files in above, or click the upload area to get started.</p>
      </div>

      <!-- Searching -->
      <div v-else-if="!loading && searching" class="empty-state">
        <SpinnerView />
      </div>

      <!-- No Search Results -->
      <div v-else-if="!loading && isSearchActive && filteredItems.length === 0" class="empty-state">
        <span class="empty-state-icon">🔍</span>
        <p class="empty-state-title">{{ searchQuery.trim() ? `No matches for "${searchQuery.trim()}"` : 'No files match these filters' }}</p>
      </div>

      <!-- Search pagination -->
      <div v-if="isSearchActive && !searching && searchTotal > 0" class="flex flex-col items-center gap-2">
        <p class="item-count-label text-sm" style="color: var(--text-secondary);">
          {{ searchTotal }} {{ searchTotal === 1 ? 'file' : 'files' }} found
        </p>
        <PaginationControls
          :page="searchPage"
          :limit="limit"
          :total="searchTotal"
          @update:page="changeSearchPage"
        />
      </div>

      <!-- Pagination -->
      <div v-if="!isSearchActive && totalItemsCount > 0" class="flex flex-col items-center gap-2">
        <p class="item-count-label text-sm" style="color: var(--text-secondary);">
          Showing {{ currentPageCount }} of {{ totalItemsCount }} items
        </p>
        <PaginationControls
          :page="page"
          :limit="limit"
          :total="total"
          @update:page="changePage"
        />
      </div>
    </div>

    <!-- Share File Modal -->
    <AppModal :show="!!sharingFile" width="520px" @close="closeShareModal">
      <template #header>
        <div>
          <h3 class="text-lg font-bold mb-1">Share "{{ sharingFile?.name }}"</h3>
          <p class="text-sm share-modal-subtext">Anyone with the link can view and download this file.</p>
        </div>
      </template>

      <!-- Loading existing links -->
      <div v-if="sharesLoading" class="flex justify-center py-6">
        <svg class="animate-spin h-6 w-6" style="color: var(--primary-active);" xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24">
          <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4"/>
          <path class="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8v8z"/>
        </svg>
      </div>

      <template v-else>
        <!-- Active links list -->
        <div class="mb-4">
          <p class="text-sm font-semibold share-modal-subtext mb-2">
            Active links<span v-if="shareLinks.length"> ({{ shareLinks.length }})</span>
          </p>
          <div v-if="shareLinks.length === 0" class="text-sm share-modal-muted py-2 text-center">
            No active links for this file.
          </div>
          <div v-else class="flex flex-col gap-2">
            <div
              v-for="link in shareLinks"
              :key="link.token"
              class="share-link-row flex items-center gap-2 rounded px-3 py-2 text-sm"
            >
              <span class="flex-1 font-mono text-xs share-modal-subtext truncate">{{ shareLinkURL(link.token) }}</span>
              <span v-if="link.has_password" class="text-xs share-modal-muted whitespace-nowrap shrink-0" title="Password protected">🔒</span>
              <span class="text-xs share-modal-muted whitespace-nowrap shrink-0">
                {{ link.download_count ?? 0 }}<template v-if="link.max_downloads"> of {{ link.max_downloads }}</template> {{ link.download_count === 1 ? 'download' : 'downloads' }}
              </span>
              <span class="text-xs share-modal-muted whitespace-nowrap shrink-0">
                {{ link.expires_at ? formatExpiry(link.expires_at) : 'Never expires' }}
              </span>
              <AppButton @click="copyShareToken(link.token)" size="sm" class="shrink-0">
                {{ shareTokenCopied[link.token] ? '✓' : 'Copy' }}
              </AppButton>
              <AppButton @click="revokeShareLink(link.token)" variant="danger-subtle" size="sm" class="shrink-0">
                Revoke
              </AppButton>
            </div>
          </div>
        </div>

        <hr class="mb-4 share-modal-divider"/>

        <!-- New link -->
        <p class="text-sm font-semibold share-modal-subtext mb-2">Create new link</p>
        <div class="mb-4">
          <label class="block text-xs font-medium share-modal-muted mb-1">Expires (optional)</label>
          <input
            v-model="shareExpiresAt"
            type="datetime-local"
            class="w-full text-sm"
          />
        </div>

        <div class="mb-4">
          <label for="sharePassword" class="block text-xs font-medium share-modal-muted mb-1">Password (optional, 4–128 characters)</label>
          <input
            id="sharePassword"
            v-model="sharePassword"
            type="password"
            autocomplete="new-password"
            maxlength="128"
            class="w-full text-sm"
          />
        </div>

        <div class="mb-4">
          <label for="shareMaxDownloads" class="block text-xs font-medium share-modal-muted mb-1">Max downloads (optional, blank for no limit)</label>
          <input
            id="shareMaxDownloads"
            v-model="shareMaxDownloads"
            type="number"
            min="1"
            step="1"
            class="w-full text-sm"
          />
        </div>

        <div class="flex items-center gap-2">
          <input
            id="shareRequireLogin"
            v-model="shareRequireLogin"
            type="checkbox"
            class="rounded"
          />
          <label for="shareRequireLogin" class="text-sm share-modal-subtext select-none cursor-pointer">Require login to access</label>
        </div>
      </template>

      <template #footer>
        <AppButton @click="closeShareModal" variant="secondary" size="sm">Close</AppButton>
        <AppButton @click="generateShareLink" :disabled="shareGenerating || sharesLoading" size="sm">
          {{ shareGenerating ? 'Generating…' : 'Generate Link' }}
        </AppButton>
      </template>
    </AppModal>

    <!-- Share with other users -->
    <UserShareModal
      :item="userSharingItem"
      @close="userSharingItem = null"
    />

    <!-- Share Folder Modal -->
    <AppModal :show="!!sharingFolder" width="520px" @close="closeFolderShareModal">
      <template #header>
        <div>
          <h3 class="text-lg font-bold mb-1">Share "{{ sharingFolder?.name }}"</h3>
          <p class="text-sm share-modal-subtext">Anyone with the link can browse and download all files in this folder.</p>
        </div>
      </template>

      <div v-if="folderSharesLoading" class="flex justify-center py-6">
        <svg class="animate-spin h-6 w-6" style="color: var(--primary-active);" xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24">
          <circle class="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4"/>
          <path class="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8v8z"/>
        </svg>
      </div>

      <template v-else>
        <div class="mb-4">
          <p class="text-sm font-semibold share-modal-subtext mb-2">
            Active links<span v-if="folderShareLinks.length"> ({{ folderShareLinks.length }})</span>
          </p>
          <div v-if="folderShareLinks.length === 0" class="text-sm share-modal-muted py-2 text-center">
            No active links for this folder.
          </div>
          <div v-else class="flex flex-col gap-2">
            <div
              v-for="link in folderShareLinks"
              :key="link.token"
              class="share-link-row flex items-center gap-2 rounded px-3 py-2 text-sm"
            >
              <span class="flex-1 font-mono text-xs share-modal-subtext truncate">{{ folderShareLinkURL(link.token) }}</span>
              <span v-if="link.has_password" class="text-xs share-modal-muted whitespace-nowrap shrink-0" title="Password protected">🔒</span>
              <span class="text-xs share-modal-muted whitespace-nowrap shrink-0">
                {{ link.expires_at ? formatExpiry(link.expires_at) : 'Never expires' }}
              </span>
              <AppButton @click="copyFolderShareToken(link.token)" size="sm" class="shrink-0">
                {{ folderShareTokenCopied[link.token] ? '✓' : 'Copy' }}
              </AppButton>
              <AppButton @click="revokeFolderShareLink(link.token)" variant="danger-subtle" size="sm" class="shrink-0">
                Revoke
              </AppButton>
            </div>
          </div>
        </div>

        <hr class="mb-4 share-modal-divider"/>

        <p class="text-sm font-semibold share-modal-subtext mb-2">Create new link</p>
        <div class="mb-4">
          <label class="block text-xs font-medium share-modal-muted mb-1">Expires (optional)</label>
          <input
            v-model="folderShareExpiresAt"
            type="datetime-local"
            class="w-full text-sm"
          />
        </div>

        <div class="mb-4">
          <label for="folderSharePassword" class="block text-xs font-medium share-modal-muted mb-1">Password (optional, 4–128 characters)</label>
          <input
            id="folderSharePassword"
            v-model="folderSharePassword"
            type="password"
            autocomplete="new-password"
            maxlength="128"
            class="w-full text-sm"
          />
        </div>

        <div class="mb-4 flex items-center gap-2">
          <input
            id="folderShareRequireLogin"
            v-model="folderShareRequireLogin"
            type="checkbox"
            class="rounded"
          />
          <label for="folderShareRequireLogin" class="text-sm share-modal-subtext select-none cursor-pointer">Require login to access</label>
        </div>

        <div class="mb-4 flex items-center gap-2">
          <input
            id="folderShareAllowUpload"
            v-model="folderShareAllowUpload"
            type="checkbox"
            class="rounded"
          />
          <label for="folderShareAllowUpload" class="text-sm share-modal-subtext select-none cursor-pointer">Allow file uploads</label>
        </div>

        <div v-if="folderShareAllowUpload">
          <label class="block text-xs font-medium share-modal-muted mb-1">Max upload size in MB (0 = server default)</label>
          <input
            v-model.number="folderShareMaxFileSizeMB"
            type="number"
            min="0"
            placeholder="0"
            class="w-full text-sm"
          />
        </div>
      </template>

      <template #footer>
        <AppButton @click="closeFolderShareModal" variant="secondary" size="sm">Close</AppButton>
        <AppButton @click="generateFolderShareLink" :disabled="folderShareGenerating || folderSharesLoading" size="sm">
          {{ folderShareGenerating ? 'Generating…' : 'Generate Link' }}
        </AppButton>
      </template>
    </AppModal>

    <!-- Move Items Modal -->
    <AppModal
      :show="movingFileIds.length > 0 || movingFolderIds.length > 0"
      width="24rem"
      @close="closeMoveModal"
    >
      <template #header>
        <div>
          <h3 class="text-lg font-bold mb-1">
            {{ movingSingleName ? `Move "${movingSingleName}"` : `Move ${movingFileIds.length + movingFolderIds.length} items` }}
          </h3>
          <p class="text-sm share-modal-subtext">Choose a destination folder.</p>
        </div>
      </template>

      <div class="move-picker-breadcrumbs flex items-center flex-wrap gap-1 mb-2 text-sm">
        <button class="move-picker-crumb" @click="loadMoveFolder('')">Home</button>
        <template v-for="bc in moveBreadcrumbs" :key="bc.folder_id">
          <span class="share-modal-muted">/</span>
          <button class="move-picker-crumb" @click="loadMoveFolder(bc.folder_id)">{{ bc.label }}</button>
        </template>
      </div>

      <div class="move-picker-list">
        <div v-if="moveLoading" class="flex justify-center py-6">
          <SpinnerView />
        </div>
        <template v-else>
          <div v-if="moveFolders.length === 0" class="text-sm share-modal-muted text-center py-4">
            No subfolders here.
          </div>
          <button
            v-for="folder in moveFolders"
            :key="folder.uuid"
            class="move-picker-item"
            @click="loadMoveFolder(folder.uuid)"
          >
            📁 {{ folder.name }}
          </button>
        </template>
      </div>

      <template #footer>
        <AppButton @click="closeMoveModal" variant="secondary" size="sm">Cancel</AppButton>
        <AppButton @click="confirmMove" :disabled="moving || moveLoading" size="sm">
          {{ moving ? 'Moving…' : 'Move Here' }}
        </AppButton>
      </template>
    </AppModal>

    <!-- Name conflicts found by a move -->
    <AppModal
      :show="pendingConflicts.length > 0"
      title="Name conflict"
      width="26rem"
      @close="pendingConflicts = []"
    >
      <p class="text-sm share-modal-subtext mb-2">
        The destination already has {{ pendingConflicts.length === 1 ? 'an item' : 'items' }} with the same
        {{ pendingConflicts.length === 1 ? 'name' : 'names' }}:
      </p>
      <ul class="conflict-list text-sm mb-2">
        <li v-for="item in pendingConflicts" :key="item.type + item.name">
          {{ item.type === 'folder' ? '📁' : '📄' }} {{ item.name }}
        </li>
      </ul>
      <p class="text-sm share-modal-muted">
        Replacing moves the existing {{ pendingConflicts.length === 1 ? 'item' : 'items' }} to the trash, where
        {{ pendingConflicts.length === 1 ? 'it' : 'they' }} can be restored.
      </p>

      <template #footer>
        <AppButton variant="secondary" size="sm" @click="pendingConflicts = []">Cancel</AppButton>
        <AppButton variant="secondary" size="sm" @click="resolveConflicts('skip')">Skip</AppButton>
        <AppButton variant="secondary" size="sm" @click="resolveConflicts('replace')">Replace</AppButton>
        <AppButton size="sm" @click="resolveConflicts('keep_both')">Keep both</AppButton>
      </template>
    </AppModal>

    <!-- File Viewer -->
    <FileViewer
      v-if="viewingFile"
      :file="viewingFile"
      :download-url="getDownloadURL(viewingFile.uuid)"
      @close="closeFileViewer"
    />

  </div>
</template>

<script setup lang="ts">
import AppButton from './components/AppButton.vue'
import AppModal from './components/AppModal.vue'
import BreadCrumbs from './components/BreadCrumbs.vue'
import { ref, onMounted, onUnmounted, watch, nextTick, computed } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import api from '@/utils/api';
import { FILE_CATEGORIES } from '@/utils/fileTypes';
import type { Breadcrumb, FolderAccess, FolderItem, FolderContents, SearchResponse } from '@/types/folder';
import SpinnerView from './components/SpinnerView.vue';
import ErrorMessage from './components/ErrorMessage.vue';
import PaginationControls from './components/PaginationControls.vue';
import FileUploader from '@/components/FileUploader.vue';
import FileUsageBar from '@/components/FileUsageBar.vue';
import FileViewer from '@/components/FileViewer.vue';
import UserShareModal from '@/components/UserShareModal.vue';
import { useUsersStore } from '../stores/users';
import { confirm } from '@/composables/confirm';
import { DRIVE_ITEMS_DRAG_TYPE, isDriveItemsDrag } from '@/utils/drag';

const route = useRoute();
const emit = defineEmits(['close-menu']);
const router = useRouter();
const loading = ref(false);
const serverMax = ref(0);
const uploadChunkSize = ref(16 * 1024 * 1024);
const fileSharingEnabled = computed(() => usersStore.fileSharingEnabled);
const folderSharingEnabled = computed(() => usersStore.folderSharingEnabled);
const maxFileSize = computed(() => {
  if (serverMax.value === 0) return 0;
  const { quota, spaceUsed } = usersStore.userData.data;
  if (quota === 0) return serverMax.value;
  const remaining = quota - spaceUsed;
  return remaining < serverMax.value ? remaining : serverMax.value;
});
const error = ref<string | undefined>();
const items = ref<FolderItem[]>([]);
const breadcrumbs = ref<Breadcrumb[]>([]);
const pageTitle = computed(() => breadcrumbs.value[breadcrumbs.value.length - 1]?.label ?? 'Drive');
const page = ref(1);
const limit = ref(50);
const total = ref(0);
const currentPageCount = computed(() => items.value.length);
const totalItemsCount = computed(() => total.value);
const currentFolderId = ref<string>('');
const usersStore = useUsersStore();

// The caller's role in the folder being shown. Their own drive is always
// 'owner'; inside a folder shared with them it's 'editor' or 'viewer', which
// limits what the page offers (the server enforces the same rules).
const access = ref<FolderAccess>('owner');
const isOwner = computed(() => access.value === 'owner');
const canEdit = computed(() => access.value !== 'viewer');

// ----- Share with other users -----
const userSharingItem = ref<FolderItem | null>(null);

function openUserShareModal(item: FolderItem) {
  userSharingItem.value = item;
}

// ----- Modal State -----
const viewingFile = ref<FolderItem | null>(null);

function openFileViewer(file: FolderItem) {
  viewingFile.value = file;
  router.push({ query: { ...route.query, preview: file.uuid } });
}

function closeFileViewer() {
  router.back();
}

watch(
  () => route.query.preview,
  (previewId) => {
    if (!previewId) {
      viewingFile.value = null;
    } else if (previewId !== viewingFile.value?.uuid) {
      viewingFile.value = filteredItems.value.find(i => i.type === 'file' && i.uuid === previewId) ?? null;
    }
  }
);

// ----- Name Modal State (shared by Create Folder, Rename File, Rename Folder) -----
type NameModalMode = 'create-folder' | 'rename-file' | 'rename-folder'
const nameModalMode = ref<NameModalMode | null>(null)
const nameModalValue = ref('')
const nameModalError = ref('')
const nameInputRef = ref<HTMLInputElement | null>(null)
const renamingFile = ref<FolderItem | null>(null)
const renamingFolder = ref<FolderItem | null>(null)

const nameModalTitle = computed(() => {
  switch (nameModalMode.value) {
    case 'create-folder': return 'Create Folder'
    case 'rename-file': return 'Rename File'
    case 'rename-folder': return 'Rename Folder'
    default: return ''
  }
})
const nameModalLabel = computed(() => nameModalMode.value === 'create-folder' ? 'Folder Name' : 'New Name')
const nameModalConfirmLabel = computed(() => nameModalMode.value === 'create-folder' ? 'Create' : 'Save')

function openCreateFolderModal() {
  nameModalMode.value = 'create-folder'
  nameModalValue.value = ''
  nameModalError.value = ''
}

function openFileEditModal(file: FolderItem) {
  nameModalMode.value = 'rename-file'
  renamingFile.value = file
  nameModalValue.value = file.name
  nameModalError.value = ''
}

function openFolderEditModal(folder: FolderItem) {
  nameModalMode.value = 'rename-folder'
  renamingFolder.value = folder
  nameModalValue.value = folder.name
  nameModalError.value = ''
}

// nameFailureMessage explains why creating or renaming something to name
// failed: a 409 means the folder already holds an item with that name.
function nameFailureMessage(status: number, kind: string, name: string): string {
  if (status === 409) return `A ${kind} named "${name}" already exists here.`
  return `Could not save "${name}".`
}

function closeNameModal() {
  nameModalMode.value = null
  nameModalValue.value = ''
  nameModalError.value = ''
  renamingFile.value = null
  renamingFolder.value = null
}

function confirmNameModal() {
  if (nameModalMode.value === 'create-folder') createFolder()
  else if (nameModalMode.value === 'rename-file') saveFileName()
  else if (nameModalMode.value === 'rename-folder') saveFolderName()
}

watch(nameModalMode, async (mode) => {
  if (mode) {
    await nextTick()
    nameInputRef.value?.focus()
  }
})

// ----- Move Items State -----
const movingFileIds = ref<string[]>([]);
const movingFolderIds = ref<string[]>([]);
const movingSingleName = ref<string | null>(null);
const moveFolderId = ref('');
const moveFolders = ref<FolderItem[]>([]);
const moveBreadcrumbs = ref<Breadcrumb[]>([]);
const moveLoading = ref(false);
const moving = ref(false);

async function loadMoveFolder(folderId: string) {
  moveLoading.value = true;
  const response = await api({ url: `v1/folder/list/${folderId}?type=folder`, method: 'GET' });
  moveLoading.value = false;

  if (response.ok && response.body) {
    moveFolderId.value = folderId;
    moveFolders.value = (response.body.items || []) as FolderItem[];
    moveBreadcrumbs.value = response.body.breadcrumbs || [];
  } else {
    error.value = response.body?.error || 'Failed to load folders';
  }
}

function openMoveModal(item: FolderItem) {
  if (item.type === 'folder') {
    movingFolderIds.value = [item.uuid];
    movingFileIds.value = [];
  } else {
    movingFileIds.value = [item.uuid];
    movingFolderIds.value = [];
  }
  movingSingleName.value = item.name;
  loadMoveFolder(currentFolderId.value);
}

function openBulkMoveModal() {
  if (selectedFiles.value.size === 0 && selectedFolders.value.size === 0) return;
  movingFileIds.value = Array.from(selectedFiles.value);
  movingFolderIds.value = Array.from(selectedFolders.value);
  movingSingleName.value = null;
  loadMoveFolder(currentFolderId.value);
}

function closeMoveModal() {
  movingFileIds.value = [];
  movingFolderIds.value = [];
  movingSingleName.value = null;
  moveFolders.value = [];
  moveBreadcrumbs.value = [];
}

// Names that clash with what the destination already holds. Moves (from the
// "Move to…" picker or by drag and drop) are first tried with 'fail', which
// changes nothing and reports the clashes, so the user can choose what to do
// with them before anything happens.
interface NameConflict {
  type: string;
  id?: string;
  name: string;
}
type ConflictChoice = 'fail' | 'keep_both' | 'replace' | 'skip';
interface PendingMove {
  fileIds: string[];
  folderIds: string[];
  parent: string;
}
const pendingConflicts = ref<NameConflict[]>([]);
// The move the conflict prompt is about, resent with the user's choice.
let pendingMove: PendingMove | null = null;

async function confirmMove() {
  await sendMove(
    { fileIds: movingFileIds.value, folderIds: movingFolderIds.value, parent: moveFolderId.value },
    'fail',
  );
}

function resolveConflicts(choice: ConflictChoice) {
  pendingConflicts.value = [];
  if (pendingMove) sendMove(pendingMove, choice);
}

async function sendMove(move: PendingMove, conflict: ConflictChoice) {
  if (move.fileIds.length === 0 && move.folderIds.length === 0) return;
  moving.value = true;

  const response = await api({
    url: 'v1/files/bulk-move',
    method: 'PATCH',
    json: { ...move, conflict },
  });

  moving.value = false;

  if (response.status === 409 && Array.isArray(response.body?.conflicts)) {
    pendingMove = move;
    pendingConflicts.value = response.body.conflicts as NameConflict[];
    return;
  }
  pendingMove = null;

  if (!response.ok) {
    error.value = response.body?.error || 'Failed to move selected items';
  }

  clearSelection();
  closeMoveModal();
  refreshCurrentList();
}

// ----- Drag and drop to move -----
// Rows can be dragged onto a folder row or an ancestor breadcrumb to move
// them there. Dragging a selected row drags the whole selection. Moving is
// limited to owners, matching the "Move to…" menu entry.
const draggedFileIds = ref<string[]>([]);
const draggedFolderIds = ref<string[]>([]);
const dropTargetFolderId = ref<string | null>(null);

function isItemDragged(item: FolderItem): boolean {
  const ids = item.type === 'folder' ? draggedFolderIds.value : draggedFileIds.value;
  return ids.includes(item.uuid);
}

function onItemDragStart(item: FolderItem, event: DragEvent) {
  if (!isOwner.value || !event.dataTransfer) return;

  if (isItemSelected(item)) {
    draggedFileIds.value = Array.from(selectedFiles.value);
    draggedFolderIds.value = Array.from(selectedFolders.value);
  } else {
    draggedFileIds.value = item.type === 'file' ? [item.uuid] : [];
    draggedFolderIds.value = item.type === 'folder' ? [item.uuid] : [];
  }

  // The ids travel in component state; the payload only marks the drag as
  // ours (see DRIVE_ITEMS_DRAG_TYPE). Firefox won't start a drag without data.
  event.dataTransfer.setData(DRIVE_ITEMS_DRAG_TYPE, item.uuid);
  event.dataTransfer.effectAllowed = 'move';

  const count = draggedFileIds.value.length + draggedFolderIds.value.length;
  setDragLabel(event.dataTransfer, count === 1 ? item.name : `${count} items`);
}

// Replaces the browser's ghost image (a snapshot of the whole row) with a
// small label naming what is being moved.
function setDragLabel(dataTransfer: DataTransfer, label: string) {
  const ghost = document.createElement('div');
  ghost.textContent = label;
  // Inline styles because the element lives outside this component, where
  // scoped CSS doesn't reach. It sits off-screen: it only has to render.
  ghost.style.cssText = [
    'position: fixed', 'top: -1000px', 'left: -1000px',
    'padding: 6px 12px', 'border-radius: 6px', 'font-size: 0.85rem',
    'background: var(--primary)', 'color: var(--text)', 'white-space: nowrap',
  ].join(';');
  document.body.appendChild(ghost);
  dataTransfer.setDragImage(ghost, 12, 12);
  // The browser snapshots the element synchronously, so it can go right away.
  setTimeout(() => ghost.remove(), 0);
}

function onItemDragEnd() {
  draggedFileIds.value = [];
  draggedFolderIds.value = [];
  dropTargetFolderId.value = null;
}

// A folder can't be moved into itself, so a dragged folder isn't a target.
function canDropOnFolder(item: FolderItem, event: DragEvent): boolean {
  return isOwner.value
    && item.type === 'folder'
    && isDriveItemsDrag(event)
    && !draggedFolderIds.value.includes(item.uuid);
}

function onFolderDragOver(item: FolderItem, event: DragEvent) {
  if (!canDropOnFolder(item, event)) return;
  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
  dropTargetFolderId.value = item.uuid;
}

function onFolderDragLeave(item: FolderItem) {
  if (dropTargetFolderId.value === item.uuid) dropTargetFolderId.value = null;
}

function onFolderDrop(item: FolderItem, event: DragEvent) {
  if (!canDropOnFolder(item, event)) return;
  event.preventDefault();
  moveDraggedItems(item.uuid);
}

async function moveDraggedItems(parent: string) {
  const fileIds = draggedFileIds.value;
  const folderIds = draggedFolderIds.value;
  onItemDragEnd();
  if (parent === currentFolderId.value) return;

  await sendMove({ fileIds, folderIds, parent }, 'fail');
}

// ----- Share State -----
interface ShareLinkItem {
  token: string;
  expires_at: string | null;
  created_at: string;
  has_password?: boolean;
  download_count?: number;
  max_downloads?: number;
}

const sharingFile = ref<FolderItem | null>(null);
const shareExpiresAt = ref('');
const shareRequireLogin = ref(false);
const sharePassword = ref('');
const shareMaxDownloads = ref('');
const shareLinks = ref<ShareLinkItem[]>([]);
const sharesLoading = ref(false);
const shareGenerating = ref(false);
const shareTokenCopied = ref<Record<string, boolean>>({});

// file uuid -> count of active links (loaded once on mount)
const sharedFileCounts = ref<Record<string, number>>({});

// ----- Folder Share State -----
const sharingFolder = ref<FolderItem | null>(null);
const folderShareExpiresAt = ref('');
const folderSharePassword = ref('');
const folderShareRequireLogin = ref(false);
const folderShareAllowUpload = ref(false);
const folderShareMaxFileSizeMB = ref(0);
const folderShareLinks = ref<ShareLinkItem[]>([]);
const folderSharesLoading = ref(false);
const folderShareGenerating = ref(false);
const folderShareTokenCopied = ref<Record<string, boolean>>({});

// folder uuid -> count of active folder share links (loaded once on mount)
const sharedFolderCounts = ref<Record<string, number>>({});

// ----- Search / Sort -----
const searchQuery = ref('')
type SortKey = 'name' | 'size' | 'date'
const sortKey = ref<SortKey>('name')
const sortDir = ref<'asc' | 'desc'>('asc')

function toggleSort(column: SortKey) {
  if (sortKey.value === column) {
    sortDir.value = sortDir.value === 'asc' ? 'desc' : 'asc'
  } else {
    sortKey.value = column
    sortDir.value = 'asc'
  }
}

function sortIndicator(column: SortKey) {
  if (sortKey.value !== column) return ''
  return sortDir.value === 'asc' ? ' ↑' : ' ↓'
}

function formatModifiedDate(dateStr: string) {
  return new Date(dateStr).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })
}

// File search goes to the server (GET /v1/files), which matches the name
// anywhere, ignoring case, across the whole drive or under the current folder,
// and applies the type, size and date filters. Folders aren't covered by the
// search API, so a plain name search also matches the current folder's
// subfolders client-side.
type SearchScope = 'drive' | 'folder'
const MIB = 1024 * 1024
const DAY_MS = 24 * 60 * 60 * 1000
const SIZE_FILTERS: Record<string, { label: string; minSize?: number; maxSize?: number }> = {
  any: { label: 'Any size' },
  small: { label: 'Under 1 MB', maxSize: MIB - 1 },
  medium: { label: '1 MB – 100 MB', minSize: MIB, maxSize: 100 * MIB },
  large: { label: 'Over 100 MB', minSize: 100 * MIB + 1 },
}
const DATE_FILTERS: Record<string, { label: string; days?: number }> = {
  any: { label: 'Any time' },
  week: { label: 'Past 7 days', days: 7 },
  month: { label: 'Past 30 days', days: 30 },
  year: { label: 'Past year', days: 365 },
}

const searchScope = ref<SearchScope>('drive')
const searchCategory = ref('')
const searchSize = ref('any')
const searchDate = ref('any')
const showSearchFilters = ref(false)
const fileSearchResults = ref<FolderItem[] | null>(null)
const searching = ref(false)
const searchPage = ref(1)
const searchTotal = ref(0)
let searchDebounceHandle: ReturnType<typeof setTimeout> | null = null
// Responses can arrive out of order while typing; only the latest counts.
let searchSeq = 0

const activeFilterCount = computed(() =>
  [searchCategory.value !== '', searchSize.value !== 'any', searchDate.value !== 'any'].filter(Boolean).length,
)
const hasSearchFilters = computed(() => activeFilterCount.value > 0)
const isSearchActive = computed(() => searchQuery.value.trim() !== '' || hasSearchFilters.value)

// Inside a folder shared with the caller, "my drive" would search their own
// files instead, so the search stays in the folder.
watch(isOwner, (owner) => {
  if (!owner) searchScope.value = 'folder'
})

function clearSearch() {
  searchQuery.value = ''
  searchCategory.value = ''
  searchSize.value = 'any'
  searchDate.value = 'any'
}

function searchParams(query: string, folderId: string): URLSearchParams {
  const params = new URLSearchParams({
    page: String(searchPage.value),
    limit: String(limit.value),
    sort: sortDir.value,
    sortBy: sortKey.value,
  })
  if (query) params.set('q', query)
  if (searchScope.value === 'folder' && folderId) params.set('folderId', folderId)

  const category = FILE_CATEGORIES.find(c => c.key === searchCategory.value)
  for (const ext of category?.extensions ?? []) params.append('ext', ext)

  const size = SIZE_FILTERS[searchSize.value]
  if (size?.minSize !== undefined) params.set('minSize', String(size.minSize))
  if (size?.maxSize !== undefined) params.set('maxSize', String(size.maxSize))

  const days = DATE_FILTERS[searchDate.value]?.days
  if (days !== undefined) params.set('createdAfter', new Date(Date.now() - days * DAY_MS).toISOString())
  return params
}

async function runFileSearch() {
  const seq = ++searchSeq
  searching.value = true
  const response = await api({
    url: `v1/files?${searchParams(searchQuery.value.trim(), currentFolderId.value).toString()}`,
    method: 'GET',
  })
  if (seq !== searchSeq) return

  searching.value = false
  if (!response.ok) {
    error.value = response.body?.error || 'Search failed'
    fileSearchResults.value = []
    searchTotal.value = 0
    return
  }
  const body = response.body as SearchResponse
  fileSearchResults.value = (body.items ?? []).map(f => ({ ...f, type: 'file' as const }))
  searchTotal.value = body.total ?? 0
}

function scheduleFileSearch() {
  if (searchDebounceHandle) clearTimeout(searchDebounceHandle)
  if (!isSearchActive.value) {
    searchSeq++
    searching.value = false
    fileSearchResults.value = null
    searchTotal.value = 0
    return
  }
  searchDebounceHandle = setTimeout(runFileSearch, 250)
}

function changeSearchPage(newPage: number) {
  searchPage.value = newPage
  runFileSearch()
}

watch([searchQuery, currentFolderId, searchScope, searchCategory, searchSize, searchDate], () => {
  searchPage.value = 1
  scheduleFileSearch()
})

function compareItems(a: FolderItem, b: FolderItem): number {
  // Folders are always grouped ahead of files, matching the server's
  // ORDER BY; the chosen sort field only breaks ties within each group.
  if (a.type !== b.type) return a.type === 'folder' ? -1 : 1

  let cmp = 0
  if (sortKey.value === 'name') cmp = a.name.localeCompare(b.name)
  else if (sortKey.value === 'size') cmp = a.file_size - b.file_size
  else cmp = new Date(a.created_at).getTime() - new Date(b.created_at).getTime()
  return cmp * (sortDir.value === 'asc' ? 1 : -1)
}

// Listings and file search results both come sorted and paginated from the
// server (each request sends sort/sortBy). A plain name search adds the
// current folder's matching subfolders, so the combined list is re-sorted
// with the same key to put them first.
const filteredItems = computed(() => {
  if (!isSearchActive.value) return items.value

  const q = searchQuery.value.trim().toLowerCase()
  const matchedFolders = hasSearchFilters.value
    ? []
    : items.value.filter(i => i.type === 'folder' && i.name.toLowerCase().includes(q))
  const searchFiles = fileSearchResults.value ?? []
  return [...matchedFolders, ...searchFiles].sort(compareItems)
})

watch([sortKey, sortDir], () => {
  page.value = 1
  loadFolderContents(currentFolderId.value)
  if (isSearchActive.value) {
    searchPage.value = 1
    runFileSearch()
  }
})

// ----- Row "more" menu -----
const openMenuId = ref<string | null>(null)
// Set only when the menu was opened via right-click, so it renders at the
// cursor instead of the icon-btn-anchored position from the CSS default.
const rowMenuPos = ref<{ top: number; left: number } | null>(null)

// Rough menu footprint used to keep it on-screen when opened near an edge;
// exact size isn't known until render, so this just needs to be a
// reasonable upper bound for a 3-4 item menu.
const ROW_MENU_WIDTH = 160
const ROW_MENU_HEIGHT = 180

const rowMenuStyle = computed(() => {
  if (!rowMenuPos.value) return undefined
  return {
    position: 'fixed' as const,
    top: `${Math.min(rowMenuPos.value.top, window.innerHeight - ROW_MENU_HEIGHT)}px`,
    left: `${Math.min(rowMenuPos.value.left, window.innerWidth - ROW_MENU_WIDTH)}px`,
    right: 'auto',
  }
})

function toggleRowMenu(id: string) {
  rowMenuPos.value = null
  openMenuId.value = openMenuId.value === id ? null : id
}

function openRowMenuAt(id: string, event: MouseEvent) {
  rowMenuPos.value = { top: event.clientY, left: event.clientX }
  openMenuId.value = id
}

function closeRowMenu() {
  openMenuId.value = null
  rowMenuPos.value = null
}

// ----- File type badge -----
const FILE_BADGE_COLORS: Record<string, string> = {
  pdf: '#d64545',
  doc: '#3b6fd6', docx: '#3b6fd6', txt: '#3b6fd6', md: '#3b6fd6', rtf: '#3b6fd6',
  xls: 'var(--success)', xlsx: 'var(--success)', csv: 'var(--success)',
  ppt: '#d6822f', pptx: '#d6822f',
  zip: '#a67c2e', tar: '#a67c2e', gz: '#a67c2e', rar: '#a67c2e', '7z': '#a67c2e',
  mp4: '#8a4fd6', mov: '#8a4fd6', avi: '#8a4fd6', mkv: '#8a4fd6', webm: '#8a4fd6',
  mp3: '#d6478f', wav: '#d6478f', flac: '#d6478f', ogg: '#d6478f',
  js: '#5a6fd6', ts: '#5a6fd6', py: '#5a6fd6', go: '#5a6fd6', java: '#5a6fd6', c: '#5a6fd6', cpp: '#5a6fd6', json: '#5a6fd6', html: '#5a6fd6', css: '#5a6fd6', vue: '#5a6fd6',
}

function fileBadgeColor(file: FolderItem): string {
  return FILE_BADGE_COLORS[normalizedExtension(file)] || '#767676'
}

function fileBadgeLabel(file: FolderItem): string {
  const ext = normalizedExtension(file)
  return (ext || 'file').slice(0, 4).toUpperCase()
}

const selectedFolders = ref<Set<string>>(new Set())
const selectedFiles = ref<Set<string>>(new Set())

const lastItemIndex = ref<number | null>(null)

function isItemSelected(item: FolderItem): boolean {
  return item.type === 'folder' ? selectedFolders.value.has(item.uuid) : selectedFiles.value.has(item.uuid)
}

function selectItemRange(start: number, end: number) {
  // Range must be resolved against the same order the checkboxes are
  // rendered in (filteredItems), not the raw fetch order — otherwise the
  // indices from the click handler point at different items than what's on
  // screen whenever a sort is active.
  const list = filteredItems.value
  const [from, to] = start < end ? [start, end] : [end, start]

  for (let i = from; i <= to; i++) {
    const item = list[i]
    if (!item) continue
    if (item.type === 'folder') selectedFolders.value.add(item.uuid)
    else selectedFiles.value.add(item.uuid)
  }
}

function onItemCheckboxClick(item: FolderItem, index: number, event: MouseEvent) {
  if (event.shiftKey && lastItemIndex.value !== null) {
    selectItemRange(lastItemIndex.value, index)
  } else {
    const set = item.type === 'folder' ? selectedFolders.value : selectedFiles.value
    if (set.has(item.uuid)) {
      set.delete(item.uuid)
    } else {
      set.add(item.uuid)
    }
  }

  lastItemIndex.value = index
}

const hasSelection = computed(
  () => selectedFolders.value.size > 0 || selectedFiles.value.size > 0
)

const allSelected = computed(() => {
  if (filteredItems.value.length === 0) return false
  return filteredItems.value.every(isItemSelected)
})

function toggleSelectAll() {
  if (allSelected.value) {
    clearSelection()
  } else {
    selectedFolders.value = new Set(filteredItems.value.filter(i => i.type === 'folder').map(i => i.uuid))
    selectedFiles.value = new Set(filteredItems.value.filter(i => i.type === 'file').map(i => i.uuid))
  }
}

// A folder download walks the whole subtree on the backend, so it can only
// be requested on its own — not alongside other files or folders.
const canDownloadSelection = computed(() => {
  if (selectedFolders.value.size > 0) {
    return selectedFolders.value.size === 1 && selectedFiles.value.size === 0
  }
  return selectedFiles.value.size > 0
})

const downloadDisabledReason = computed(() => {
  if (canDownloadSelection.value) return ''
  if (selectedFolders.value.size > 1) {
    return 'Only one folder can be downloaded at a time'
  }
  if (selectedFolders.value.size > 0 && selectedFiles.value.size > 0) {
    return "A folder can't be downloaded alongside other files or folders"
  }
  return ''
})

function clearSelection() {
  selectedFolders.value.clear()
  selectedFiles.value.clear()
  lastItemIndex.value = null
}

async function bulkDelete() {
  const count = selectedFiles.value.size + selectedFolders.value.size
  const ok = await confirm({
    title: 'Move to trash?',
    message: `Move ${count} selected item${count === 1 ? '' : 's'} to the trash? You can restore them from there later.`,
    confirmLabel: 'Move to Trash',
    danger: true,
  });
  if (!ok) return;

  const response = await api({
    url: 'v1/files/bulk-delete',
    method: 'DELETE',
    json: {
      fileIds: Array.from(selectedFiles.value),
      folderIds: Array.from(selectedFolders.value),
    },
  })

  if (!response.ok) {
    error.value = response.body?.error || 'Failed to delete selected items'
  }

  clearSelection()
  refreshCurrentList()
}


async function createFolder() {
  const folderId = currentFolderId.value

  const response = await api({
    url: "v1/folder",
    method: "POST",
    json: {
      name: nameModalValue.value,
      parent: folderId,
    }
  });

  if (!response.ok) {
    nameModalError.value = nameFailureMessage(response.status, 'folder', nameModalValue.value);
    return;
  }

  refreshCurrentList();
  closeNameModal();
}

function changeFolder(folderId: string) {
  router.push({ path: '/', query: { folderId: folderId }})
}

function getDownloadURL(fileId: string): string {
  const baseURL = import.meta.env.VITE_APP_API_URL || '';

  return `${baseURL}v1/file/${fileId}`
}

// A single folder's zip, streamed by the backend with its subfolders. The
// server names the archive after the folder via Content-Disposition.
function getFolderDownloadURL(folderId: string): string {
  const baseURL = import.meta.env.VITE_APP_API_URL || '';
  const params = new URLSearchParams({ folderIds: folderId });

  return `${baseURL}v1/files/zip?${params.toString()}`;
}

function downloadSelectedFiles() {
  if (!canDownloadSelection.value) return;

  const baseURL = import.meta.env.VITE_APP_API_URL || '';
  const params = new URLSearchParams();

  if (selectedFolders.value.size > 0) {
    const [folderId] = selectedFolders.value;
    if (folderId) params.append('folderIds', folderId);
  } else {
    for (const fileId of selectedFiles.value) {
      params.append('ids', fileId);
    }
  }

  const link = document.createElement('a');
  link.href = `${baseURL}v1/files/zip?${params.toString()}`;
  link.download = 'download.zip';
  link.click();
}

// ----- File Operations -----
async function deleteFile(fileId: string, fileName: string) {
  const ok = await confirm({
    title: 'Move to trash?',
    message: `Move "${fileName}" to the trash? You can restore it from there later.`,
    confirmLabel: 'Move to Trash',
    danger: true,
  });
  if (!ok) return;

  await api({ url: "v1/file/" + fileId, method: "DELETE" })
  refreshCurrentList();
}

async function deleteFolder(folderId: string, folderName: string) {
  const ok = await confirm({
    title: 'Move to trash?',
    message: `Move "${folderName}" and everything inside it to the trash? You can restore it from there later.`,
    confirmLabel: 'Move to Trash',
    danger: true,
  });
  if (!ok) return;

  const response = await api({ url: "v1/folder/" + folderId, method: "DELETE" });

  if (response.status > 399) {
    if (response.body.error) {
      error.value = response.body.error
    }
  }

  refreshCurrentList();
}

function shareLinkURL(token: string): string {
  return `${window.location.origin}/share/${token}`
}

function formatExpiry(iso: string): string {
  return new Date(iso).toLocaleString(undefined, { dateStyle: 'short', timeStyle: 'short' })
}

async function loadAllShares() {
  const response = await api({ url: 'v1/shares', method: 'GET' })
  if (response.ok && Array.isArray(response.body)) {
    const counts: Record<string, number> = {}
    for (const link of response.body) {
      counts[link.file_id] = (counts[link.file_id] || 0) + 1
    }
    sharedFileCounts.value = counts
  }
}

async function loadAllFolderShares() {
  const response = await api({ url: 'v1/folder-shares', method: 'GET' })
  if (response.ok && Array.isArray(response.body)) {
    const counts: Record<string, number> = {}
    for (const link of response.body) {
      counts[link.folder_uuid] = (counts[link.folder_uuid] || 0) + 1
    }
    sharedFolderCounts.value = counts
  }
}

async function loadFolderShares(folderUUID: string) {
  folderSharesLoading.value = true
  const response = await api({ url: `v1/folder/${folderUUID}/shares`, method: 'GET' })
  folderSharesLoading.value = false
  if (response.ok && Array.isArray(response.body)) {
    folderShareLinks.value = response.body
  }
}

function openFolderShareModal(folder: FolderItem) {
  sharingFolder.value = folder
  folderShareExpiresAt.value = ''
  folderSharePassword.value = ''
  folderShareRequireLogin.value = false
  folderShareAllowUpload.value = false
  folderShareMaxFileSizeMB.value = 0
  folderShareLinks.value = []
  folderShareTokenCopied.value = {}
  loadFolderShares(folder.uuid)
}

function closeFolderShareModal() {
  sharingFolder.value = null
  folderShareLinks.value = []
  folderShareExpiresAt.value = ''
  folderSharePassword.value = ''
  folderShareRequireLogin.value = false
  folderShareAllowUpload.value = false
  folderShareMaxFileSizeMB.value = 0
  folderShareTokenCopied.value = {}
}

function folderShareLinkURL(token: string): string {
  return `${window.location.origin}/share/folder/${token}`
}

async function generateFolderShareLink() {
  if (!sharingFolder.value) return
  folderShareGenerating.value = true

  const body: { expires_at?: string; require_login?: boolean; allow_upload?: boolean; max_file_size?: number; password?: string } = {}
  if (folderShareExpiresAt.value) {
    body.expires_at = new Date(folderShareExpiresAt.value).toISOString()
  }
  if (folderSharePassword.value) {
    body.password = folderSharePassword.value
  }
  if (folderShareRequireLogin.value) {
    body.require_login = true
  }
  if (folderShareAllowUpload.value) {
    body.allow_upload = true
  }
  if (folderShareAllowUpload.value && folderShareMaxFileSizeMB.value > 0) {
    body.max_file_size = folderShareMaxFileSizeMB.value * 1024 * 1024
  }

  const response = await api({
    url: `v1/folder/${sharingFolder.value.uuid}/share`,
    method: 'POST',
    json: body,
  })

  folderShareGenerating.value = false

  if (response.ok && response.body?.token) {
    folderShareLinks.value.unshift({
      token: response.body.token,
      expires_at: response.body.expires_at ?? null,
      created_at: response.body.created_at,
      has_password: Boolean(body.password),
    })
    folderShareExpiresAt.value = ''
    folderSharePassword.value = ''
    const folderUUID = sharingFolder.value.uuid
    sharedFolderCounts.value[folderUUID] = (sharedFolderCounts.value[folderUUID] || 0) + 1
  } else {
    error.value = response.body?.error || 'Failed to create share link'
  }
}

async function revokeFolderShareLink(token: string) {
  const response = await api({ url: `v1/share/folder/${token}`, method: 'DELETE' })
  if (response.ok) {
    folderShareLinks.value = folderShareLinks.value.filter(l => l.token !== token)
    if (sharingFolder.value) {
      const folderUUID = sharingFolder.value.uuid
      const current = sharedFolderCounts.value[folderUUID] || 0
      if (current <= 1) {
        delete sharedFolderCounts.value[folderUUID]
      } else {
        sharedFolderCounts.value[folderUUID] = current - 1
      }
    }
  } else {
    error.value = response.body?.error || 'Failed to revoke share link'
  }
}

async function copyFolderShareToken(token: string) {
  await navigator.clipboard.writeText(folderShareLinkURL(token))
  folderShareTokenCopied.value = { ...folderShareTokenCopied.value, [token]: true }
  setTimeout(() => {
    folderShareTokenCopied.value = { ...folderShareTokenCopied.value, [token]: false }
  }, 2000)
}

async function loadFileShares(fileId: string) {
  sharesLoading.value = true
  const response = await api({ url: `v1/file/${fileId}/shares`, method: 'GET' })
  sharesLoading.value = false
  if (response.ok && Array.isArray(response.body)) {
    shareLinks.value = response.body
  }
}

function openShareModal(file: FolderItem) {
  sharingFile.value = file
  shareExpiresAt.value = ''
  shareRequireLogin.value = false
  sharePassword.value = ''
  shareMaxDownloads.value = ''
  shareLinks.value = []
  shareTokenCopied.value = {}
  loadFileShares(file.uuid)
}

function closeShareModal() {
  sharingFile.value = null
  shareLinks.value = []
  shareExpiresAt.value = ''
  shareRequireLogin.value = false
  sharePassword.value = ''
  shareMaxDownloads.value = ''
  shareTokenCopied.value = {}
}

async function generateShareLink() {
  if (!sharingFile.value) return
  shareGenerating.value = true

  const body: { expires_at?: string; require_login?: boolean; password?: string; max_downloads?: number } = {}
  if (shareExpiresAt.value) {
    body.expires_at = new Date(shareExpiresAt.value).toISOString()
  }
  if (shareRequireLogin.value) {
    body.require_login = true
  }
  if (sharePassword.value) {
    body.password = sharePassword.value
  }
  if (shareMaxDownloads.value) {
    body.max_downloads = Number(shareMaxDownloads.value)
  }

  const response = await api({
    url: `v1/file/${sharingFile.value.uuid}/share`,
    method: 'POST',
    json: body,
  })

  shareGenerating.value = false

  if (response.ok && response.body?.token) {
    shareLinks.value.unshift({
      token: response.body.token,
      expires_at: response.body.expires_at ?? null,
      created_at: response.body.created_at,
      has_password: Boolean(body.password),
      download_count: 0,
      max_downloads: body.max_downloads ?? 0,
    })
    shareExpiresAt.value = ''
    sharePassword.value = ''
    shareMaxDownloads.value = ''
    const fileId = sharingFile.value.uuid
    sharedFileCounts.value[fileId] = (sharedFileCounts.value[fileId] || 0) + 1
  } else {
    error.value = response.body?.error || 'Failed to create share link'
  }
}

async function revokeShareLink(token: string) {
  const response = await api({ url: `v1/share/${token}`, method: 'DELETE' })
  if (response.ok) {
    shareLinks.value = shareLinks.value.filter(l => l.token !== token)
    if (sharingFile.value) {
      const fileId = sharingFile.value.uuid
      const current = sharedFileCounts.value[fileId] || 0
      if (current <= 1) {
        delete sharedFileCounts.value[fileId]
      } else {
        sharedFileCounts.value[fileId] = current - 1
      }
    }
  } else {
    error.value = response.body?.error || 'Failed to revoke share link'
  }
}

async function copyShareToken(token: string) {
  await navigator.clipboard.writeText(shareLinkURL(token))
  shareTokenCopied.value = { ...shareTokenCopied.value, [token]: true }
  setTimeout(() => {
    shareTokenCopied.value = { ...shareTokenCopied.value, [token]: false }
  }, 2000)
}

async function saveFileName() {
  if (!renamingFile.value) return
  const response = await api({
    url: `v1/file/${renamingFile.value.uuid}/${nameModalValue.value}`,
    method: 'PATCH',
    json: { name: nameModalValue.value }
  })

  if (response.ok) {
    renamingFile.value.name = nameModalValue.value
    closeNameModal()
  } else {
    nameModalError.value = nameFailureMessage(response.status, 'file', nameModalValue.value)
  }
}

async function saveFolderName() {
  if (!renamingFolder.value) return
  const response = await api({
    url: `v1/folder/${renamingFolder.value.uuid}/${nameModalValue.value}`,
    method: 'PATCH',
    json: { name: nameModalValue.value }
  })

  if (response.ok) {
    renamingFolder.value.name = nameModalValue.value
    closeNameModal()
  } else {
    nameModalError.value = nameFailureMessage(response.status, 'folder', nameModalValue.value)
  }
}

const IMAGE_EXTENSIONS = new Set(['jpg', 'jpeg', 'png', 'gif', 'webp', 'svg', 'bmp'])

function normalizedExtension(file: FolderItem): string {
  return (file.extension || '').replace(/^\./, '').toLowerCase()
}

function isImageFile(file: FolderItem): boolean {
  return IMAGE_EXTENSIONS.has(normalizedExtension(file))
}

function formatFileSize(bytes: number): string {
  if (bytes === 0) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB']
  const i = Math.floor(Math.log(bytes) / Math.log(k))
  return Math.round(bytes / Math.pow(k, i) * 100) / 100 + ' ' + sizes[i]
}

// ----- Folder Contents -----
async function loadFolderContents(folderId: string = '') {
  loading.value = true

  try {
    const params = new URLSearchParams({
      sort: sortDir.value,
      sortBy: sortKey.value,
      page: String(page.value),
      limit: String(limit.value),
    })
    const response = await api({
      url: `v1/folder/list/${folderId}?${params.toString()}`,
      method: 'GET'
    })

    if (response.ok && response.body) {
      const contents = response.body as FolderContents
      items.value = contents.items || []
      access.value = contents.access || 'owner'
      breadcrumbs.value = contents.breadcrumbs || []
      if (access.value !== 'owner' && breadcrumbs.value.length > 0) {
        // The trail starts at "Drive", the caller's own root — but a shared
        // folder lives in someone else's drive, so lead back to the list of
        // things shared with them instead.
        breadcrumbs.value = [
          { label: 'Shared with me', folder_id: '', path: '/shared' },
          ...breadcrumbs.value.slice(1),
        ]
      }
      page.value = contents.page || 1
      limit.value = contents.limit || limit.value
      total.value = contents.total || 0
    } else {
      error.value = response.body?.error || response.body?.message || 'Failed to load folder contents'
    }
  } catch (e) {
    error.value = 'An error occurred while loading folder contents'
    console.error(e)
  } finally {
    loading.value = false
  }
}

function changePage(newPage: number) {
  page.value = newPage
  loadFolderContents(currentFolderId.value)
}

function handleUploadError(message: string) {
  error.value = message
}

function handleFileUploaded(file: FolderItem & { parent?: string }) {
  // Show the file immediately; the final `upload` event still triggers a
  // full refresh once the whole batch is done, which reconciles this.
  if ((file.parent || '') === currentFolderId.value) {
    items.value.push(file)
  }
}

function refreshCurrentList() {
  emit("close-menu")
  // if we have a folderid in a redirect somewhere, then we need to override our current state
  const folderId = (route.params.folderId as string) || (route.query.folderId as string) || ''

  currentFolderId.value = folderId

  route.params.folderId = currentFolderId.value

  page.value = 1
  loadFolderContents(currentFolderId.value)

  usersStore.pullMe()
}

// Scoped to the route's folder id explicitly (rather than watchEffect) so
// this only fires on navigation — watchEffect would also pick up whatever
// refreshCurrentList happens to read internally (e.g. sortDir/sortKey via
// loadFolderContents), causing spurious reloads and a stray pullMe() call
// whenever the sort controls change.
watch(
  () => [route.params.folderId, route.query.folderId],
  () => {
    clearSelection()
    refreshCurrentList()
  },
  { immediate: true }
)

async function getDashboardInfo() {
  const response = await api({
    url: "v1/dashboard",
    method: "GET",
  });

  if (!response.ok) {
    return;
  }

  // 200MiB
  const defaultSize = 209715200;
  serverMax.value = response.body.maxFileSize || defaultSize;
  uploadChunkSize.value = response.body.uploadChunkSize || uploadChunkSize.value;
  usersStore.fileSharingEnabled = response.body.fileSharingEnabled !== false;
  usersStore.folderSharingEnabled = response.body.folderSharingEnabled !== false;
}

function handleDocumentClick() {
  closeRowMenu()
}

onMounted(async () => {
  // refreshCurrentList() already runs once via the immediate route watcher above.
  await getDashboardInfo();
  if (fileSharingEnabled.value) {
    loadAllShares();
  }
  if (folderSharingEnabled.value) {
    loadAllFolderShares();
  }
  document.addEventListener('click', handleDocumentClick);
});

onUnmounted(() => {
  document.removeEventListener('click', handleDocumentClick);
});
</script>

<style scoped>
.folder-contents {
  width: 100%;
  max-width: 1000px;
}

.items-section {
  width: 100%;
}

.items-list {
  width: 100%;
}

.folder-info {
  flex: 1;
}

.folder-item,
.file-item {
  cursor: pointer;
  transition: background-color 0.15s, box-shadow 0.15s;
}

.folder-item:hover,
.file-item:hover,
.item--menu-open {
  background-color: var(--gray-3);
}

.item--dragging {
  opacity: 0.5;
}

.item--drop-target {
  background-color: var(--primary);
  box-shadow: inset 0 0 0 2px var(--primary-active);
}

.item--selected {
  background-color: var(--gray-3);
  box-shadow: inset 0 0 0 1px var(--primary-active);
}

.row-checkbox {
  width: 1.25em;
  height: 1.25em;
  flex-shrink: 0;
  cursor: pointer;
}

.folder-icon {
  font-size: 1.5em;
}

.file-thumb {
  width: 2em;
  height: 2em;
  object-fit: cover;
  border-radius: 4px;
  flex-shrink: 0;
}

.file-icon-badge {
  flex-shrink: 0;
  display: inline-flex;
}

.file-icon-svg {
  width: 2em;
  height: 2em;
}

.folder-name,
.file-name {
  font-weight: 500;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.file-size {
  color: var(--text-secondary, #666);
  font-size: 0.85em;
  white-space: nowrap;
  width: 90px;
  flex-shrink: 0;
  text-align: right;
}

.file-modified {
  color: var(--text-secondary, #666);
  font-size: 0.85em;
  white-space: nowrap;
  width: 120px;
  flex-shrink: 0;
  text-align: right;
}

.items-header {
  width: 100%;
  font-size: 0.85em;
  font-weight: 600;
  color: var(--text-secondary);
  border-bottom: 1px solid var(--gray-4);
}

.row-checkbox-spacer {
  width: 1.25em;
  flex-shrink: 0;
}

.row-actions-spacer {
  width: 4.3em;
  flex-shrink: 0;
}

.col-name {
  flex: 1;
  min-width: 0;
}

.col-size,
.col-modified {
  width: 90px;
  flex-shrink: 0;
  text-align: right;
}

.col-modified {
  width: 120px;
}

.sortable-header {
  cursor: pointer;
  user-select: none;
  white-space: nowrap;
}

.sortable-header:hover {
  color: var(--text-primary, inherit);
}

/* Row actions: quieter by default, fully visible on row hover/focus */
.row-actions {
  opacity: 0.5;
  transition: opacity 0.15s;
  flex-shrink: 0;
}

.folder-item:hover .row-actions,
.file-item:hover .row-actions,
.item--selected .row-actions,
.row-actions--menu-open {
  opacity: 1;
}

.icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 1.9em;
  height: 1.9em;
  border-radius: 6px;
  cursor: pointer;
  position: relative;
}

.icon-btn:hover {
  background-color: var(--gray-4);
}

.icon-btn a {
  display: inline-flex;
}

.row-menu-wrap {
  position: relative;
}

.row-menu {
  position: absolute;
  right: 0;
  top: calc(100% + 4px);
  background-color: var(--gray-2);
  border: 1px solid var(--gray-4);
  border-radius: 8px;
  padding: var(--space-1);
  display: flex;
  flex-direction: column;
  min-width: 120px;
  z-index: 20;
  box-shadow: var(--shadow-md);
}

.row-menu-item {
  text-align: left;
  padding: var(--space-2) var(--space-3);
  border-radius: 6px;
  color: var(--text);
  font-size: 0.85rem;
  cursor: pointer;
}

.row-menu-item:hover {
  background-color: var(--gray-4);
}

.row-menu-item--danger {
  color: var(--danger);
}

.breadcrumb-bar {
  padding-bottom: 0.6rem;
  border-bottom: 1px solid var(--gray-4);
  font-size: 0.95rem;
}

.toolbar {
  margin-bottom: calc(-1 * var(--space-2));
}

.search-input-wrap {
  position: relative;
  display: inline-flex;
  align-items: center;
}

.search-input {
  height: 36px !important;
  width: 200px;
  font-size: 0.85rem !important;
  padding-right: 28px !important;
}

.search-clear-button {
  position: absolute;
  right: 6px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 1.4em;
  height: 1.4em;
  border-radius: 999px;
  font-size: 0.7rem;
  color: var(--text-tertiary);
  cursor: pointer;
}

.search-filters {
  padding: var(--space-3);
  border-radius: 8px;
  background-color: var(--gray-2);
}

.search-filter {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: 0.85rem;
  color: var(--text-secondary);
}

.search-filter select {
  background-color: var(--gray-4);
  color: var(--text);
  border-radius: 6px;
  padding: 6px 8px;
  font-size: 0.85rem;
}

.result-location {
  margin-left: 8px;
  padding: 0;
  font-size: 0.8rem;
  color: var(--accent);
  cursor: pointer;
}

.result-location:hover {
  color: var(--accent-hover);
  text-decoration: underline;
}

.search-clear-button:hover {
  background-color: var(--gray-4);
  color: var(--text);
}

.empty-state {
  text-align: center;
  padding: 3rem 1rem;
  color: var(--text-secondary, #666);
}

.empty-state-icon {
  font-size: 2.5rem;
  display: block;
  margin-bottom: 0.75rem;
  opacity: 0.8;
}

.empty-state-title {
  font-weight: 600;
  color: var(--text);
  margin: 0 0 0.25rem 0;
}

.empty-state-hint {
  font-size: 0.85rem;
  margin: 0;
}

.share-modal-subtext {
  color: var(--text-secondary);
}

.name-input {
  border: 1px solid var(--gray-5) !important;
}

.name-input:focus {
  border-color: var(--accent) !important;
  box-shadow: 0 0 0 3px rgba(107, 111, 230, 0.25);
}

.share-modal-muted {
  color: var(--text-tertiary);
}

.share-modal-divider {
  border-color: var(--gray-4);
}

.share-link-row {
  background-color: var(--gray);
  border: 1px solid var(--gray-4);
}

.conflict-list {
  max-height: 10rem;
  overflow-y: auto;
  padding-left: 0.25rem;
  list-style: none;
}

.move-picker-breadcrumbs {
  max-height: 3.5rem;
  overflow-y: auto;
}

.move-picker-crumb {
  color: var(--accent);
  cursor: pointer;
  padding: 0.1rem 0.25rem;
  border-radius: 4px;
}

.move-picker-crumb:hover {
  background-color: var(--gray-4);
}

.move-picker-list {
  border: 1px solid var(--gray-4);
  border-radius: 8px;
  max-height: 220px;
  overflow-y: auto;
  padding: 4px;
}

.move-picker-item {
  display: block;
  width: 100%;
  text-align: left;
  padding: 0.5rem 0.6rem;
  border-radius: 6px;
  cursor: pointer;
  color: var(--text);
}

.move-picker-item:hover {
  background-color: var(--gray-4);
}

.bulk-actions-bar {
  background-color: var(--gray-2);
  border: 1px solid var(--gray-4);
  box-shadow: var(--shadow-sm);
}

.shared-badge {
  display: inline-flex;
  align-items: center;
  font-size: 0.7rem;
  font-weight: 600;
  color: var(--accent);
  background-color: var(--gray-4);
  border-radius: 999px;
  padding: 0.1rem 0.45rem;
  margin-left: 0.4rem;
  vertical-align: middle;
  white-space: nowrap;
}
</style>
