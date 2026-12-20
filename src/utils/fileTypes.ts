// File categories by extension (lowercase, no dot), in a fixed order. Each
// has a fixed slot of the categorical chart palette, validated for color
// blindness and contrast on the card surface (--gray-2), so a category keeps
// its color wherever it's drawn. Extensions not listed fall under "Other".
export const FILE_CATEGORIES = [
  { key: 'image', label: 'Images', color: '#338ced', extensions: ['jpg', 'jpeg', 'png', 'gif', 'webp', 'svg', 'bmp', 'heic', 'heif', 'tif', 'tiff', 'raw', 'ico'] },
  { key: 'video', label: 'Video', color: '#e76624', extensions: ['mp4', 'mov', 'avi', 'mkv', 'webm', 'm4v', 'wmv', 'flv'] },
  { key: 'audio', label: 'Audio', color: '#00a888', extensions: ['mp3', 'wav', 'flac', 'ogg', 'm4a', 'aac', 'opus', 'wma'] },
  { key: 'document', label: 'Documents', color: '#d28e05', extensions: ['pdf', 'doc', 'docx', 'txt', 'md', 'rtf', 'odt', 'xls', 'xlsx', 'csv', 'ods', 'ppt', 'pptx', 'odp', 'epub'] },
  { key: 'archive', label: 'Archives', color: '#e24d8b', extensions: ['zip', 'tar', 'gz', 'tgz', 'rar', '7z', 'bz2', 'xz', 'zst', 'iso'] },
  { key: 'code', label: 'Code', color: '#0aac23', extensions: ['js', 'ts', 'py', 'go', 'java', 'c', 'cpp', 'h', 'rs', 'rb', 'php', 'json', 'html', 'css', 'vue', 'sh', 'sql', 'yaml', 'yml', 'xml'] },
] as const

// "Other" is a neutral gray rather than a palette hue.
export const OTHER_FILE_CATEGORY = { key: 'other', label: 'Other', color: '#7d7f8c' } as const

export type FileCategory = (typeof FILE_CATEGORIES)[number]

const categoryByExtension = new Map<string, string>(
  FILE_CATEGORIES.flatMap(c => c.extensions.map(ext => [ext, c.key] as [string, string])),
)

// categoryKeyForExtension returns the key of the category ext belongs to, or
// OTHER_FILE_CATEGORY.key.
export function categoryKeyForExtension(ext: string): string {
  return categoryByExtension.get(ext) ?? OTHER_FILE_CATEGORY.key
}
