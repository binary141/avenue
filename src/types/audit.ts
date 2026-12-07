// One recorded action, as returned by GET /v1/audit/events. userId is 0 for
// actions with no signed-in user, in which case userEmail is empty.
export interface AuditEvent {
  id: number
  type: string
  userId: number
  userEmail: string
  ipAddress: string
  body: Record<string, unknown>
  occurredAt: string
}

// nextCursor is empty on the last page. Pass it back as `before` to get the
// next, older, page.
export interface ListAuditEventsResponse {
  events: AuditEvent[]
  nextCursor?: string
}
