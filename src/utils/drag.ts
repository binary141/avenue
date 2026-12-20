// DRIVE_ITEMS_DRAG_TYPE marks a drag that started on a drive row, as opposed
// to files dragged in from the desktop. Drop targets check for it during
// dragover (when only the types, not the data, are readable), so a desktop
// file drop still reaches the uploader and an item drag never does.
export const DRIVE_ITEMS_DRAG_TYPE = 'application/x-avenue-items'

export function isDriveItemsDrag(event: DragEvent): boolean {
  return event.dataTransfer?.types.includes(DRIVE_ITEMS_DRAG_TYPE) ?? false
}
