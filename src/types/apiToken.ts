// Mirrors sdk.APIToken: a personal access token as listed to its owner.
export interface APIToken {
  id: number
  name: string
  // The token's first characters, to tell tokens apart.
  prefix: string
  createdAt: string
  // null for a token that never expires.
  expiresAt: string | null
  lastUsedAt: string | null
  lastUsedIp: string
}

// Mirrors sdk.CreatedAPIToken: the token itself is only returned on creation.
export interface CreatedAPIToken extends APIToken {
  token: string
}
