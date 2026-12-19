package db

import (
	"crypto/sha256"
	"encoding/hex"
)

// HashToken returns the hex SHA-256 of a session or password-reset token,
// which is all the database stores. Tokens are random UUIDs, so a fast hash
// is enough: there is nothing to brute-force the way there is with passwords.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
