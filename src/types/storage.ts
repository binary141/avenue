import type { File } from './folder'

// Mirrors sdk.V1StorageResponse (GET /v1/storage).
export interface StorageUsage {
  fileCount: number
  bytes: number
}

export interface StorageTypeUsage extends StorageUsage {
  // Lowercase, without the dot; '' for files with no extension.
  extension: string
}

export interface StorageFolderUsage extends StorageUsage {
  folderId: string
  name: string
}

export interface StorageFile extends File {
  // The file's folder, '' for a file in the drive root.
  folder_name: string
}

export interface StorageSummary {
  quota: number
  active: StorageUsage
  trash: StorageUsage
  rootFiles: StorageUsage
  byType: StorageTypeUsage[]
  byFolder: StorageFolderUsage[]
  largestFiles: StorageFile[]
}
