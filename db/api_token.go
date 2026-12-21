package db

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/binary141/avenue/sdk"
)

// apiTokenBytes is the random part of a token: 256 bits, so a token can't be
// guessed and a fast hash (HashToken) is enough to store it.
const apiTokenBytes = 32

// apiTokenPrefixLen is how much of a token is kept in the clear to tell
// tokens apart: sdk.APITokenPrefix plus 8 random characters (48 bits).
const apiTokenPrefixLen = len(sdk.APITokenPrefix) + 8

// apiTokenTouchInterval bounds how often a token's last-used time is written,
// so a script making many requests doesn't write a row on every one.
const apiTokenTouchInterval = time.Minute

// ErrTooManyAPITokens is returned by CreateAPIToken when the user already
// holds sdk.MaxAPITokens unexpired tokens.
var ErrTooManyAPITokens = errors.New("too many api tokens")

const apiTokenColumns = `id, name, token_prefix, created_at, expires_at, last_used_at, last_used_ip`

func scanAPIToken(row rowScanner) (sdk.APIToken, error) {
	var t sdk.APIToken
	var expiresAt, lastUsedAt sql.NullTime
	if err := row.Scan(&t.ID, &t.Name, &t.Prefix, &t.CreatedAt, &expiresAt, &lastUsedAt, &t.LastUsedIP); err != nil {
		return t, fmt.Errorf("unable to scan api token: %w", err)
	}
	if expiresAt.Valid {
		t.ExpiresAt = &expiresAt.Time
	}
	if lastUsedAt.Valid {
		t.LastUsedAt = &lastUsedAt.Time
	}
	return t, nil
}

// CreateAPIToken creates a token for userID and returns it with the raw
// token, which is not stored. A nil expiresAt never expires.
func CreateAPIToken(userID int64, name string, expiresAt *time.Time) (sdk.CreatedAPIToken, error) {
	out := sdk.CreatedAPIToken{}

	raw := make([]byte, apiTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return out, fmt.Errorf("unable to generate api token (userID '%d'): %w", userID, err)
	}
	token := sdk.APITokenPrefix + base64.RawURLEncoding.EncodeToString(raw)

	tx, err := DB.Beginx()
	if err != nil {
		return out, fmt.Errorf("unable to create api token (userID '%d'): %w", userID, err)
	}
	defer func() { _ = tx.Rollback() }()

	// Locking the user serializes concurrent creates, so two can't both pass
	// the count check below.
	var locked int64
	if err := tx.QueryRow(`SELECT id FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`, userID).Scan(&locked); err != nil {
		return out, fmt.Errorf("unable to lock user for api token (userID '%d'): %w", userID, err)
	}

	var count int
	if err := tx.QueryRow(`
		SELECT COUNT(*) FROM api_tokens WHERE user_id = $1 AND COALESCE(expires_at, 'infinity') > now()
	`, userID).Scan(&count); err != nil {
		return out, fmt.Errorf("unable to count api tokens (userID '%d'): %w", userID, err)
	}
	if count >= sdk.MaxAPITokens {
		return out, ErrTooManyAPITokens
	}

	created, err := scanAPIToken(tx.QueryRow(`
		INSERT INTO api_tokens (user_id, name, token_hash, token_prefix, expires_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING `+apiTokenColumns,
		userID, name, HashToken(token), token[:apiTokenPrefixLen], expiresAt,
	))
	if err != nil {
		return out, fmt.Errorf("unable to create api token (userID '%d'): %w", userID, err)
	}

	if err := tx.Commit(); err != nil {
		return out, fmt.Errorf("unable to create api token (userID '%d'): %w", userID, err)
	}
	return sdk.CreatedAPIToken{APIToken: created, Token: token}, nil
}

// ListAPITokens returns userID's tokens, newest first.
func ListAPITokens(userID int64) ([]sdk.APIToken, error) {
	rows, err := DB.Query(`
		SELECT `+apiTokenColumns+`
		FROM api_tokens
		WHERE user_id = $1
		ORDER BY created_at DESC, id DESC
	`, userID)
	if err != nil {
		return nil, fmt.Errorf("unable to list api tokens (userID '%d'): %w", userID, err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	tokens := []sdk.APIToken{}
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, fmt.Errorf("unable to list api tokens (userID '%d'): %w", userID, err)
		}
		tokens = append(tokens, t)
	}
	return tokens, rows.Err()
}

// DeleteAPITokenForUser deletes the token with id if userID owns it. It
// returns sql.ErrNoRows when there is no such token of theirs.
func DeleteAPITokenForUser(id, userID int64) (sdk.APIToken, error) {
	t, err := scanAPIToken(DB.QueryRow(`
		DELETE FROM api_tokens WHERE id = $1 AND user_id = $2
		RETURNING `+apiTokenColumns,
		id, userID,
	))
	if err != nil {
		return t, fmt.Errorf("unable to delete api token (id '%d', userID '%d'): %w", id, userID, err)
	}
	return t, nil
}

// LookUpAPIToken returns the id and owner of token if it exists and hasn't
// expired. An unknown or expired token is (0, 0, false, nil); only database
// failures return an error.
func LookUpAPIToken(token string) (int64, int64, bool, error) {
	var id, userID int64
	err := DB.QueryRow(`
		SELECT id, user_id FROM api_tokens
		WHERE token_hash = $1 AND COALESCE(expires_at, 'infinity') > now()
	`, HashToken(token)).Scan(&id, &userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, false, fmt.Errorf("unable to look up api token: %w", err)
	}
	return id, userID, true, nil
}

// TouchAPIToken records that the token was just used from ip, at most once
// per apiTokenTouchInterval.
func TouchAPIToken(id int64, ip string) error {
	_, err := DB.Exec(`
		UPDATE api_tokens SET last_used_at = now(), last_used_ip = $2
		WHERE id = $1 AND COALESCE(last_used_at, '-infinity') < now() - make_interval(secs => $3)
	`, id, ip, apiTokenTouchInterval.Seconds())
	if err != nil {
		return fmt.Errorf("unable to record api token use (id '%d'): %w", id, err)
	}
	return nil
}

// DeleteExpiredAPITokens removes expired tokens and returns how many it
// removed.
func DeleteExpiredAPITokens() (int64, error) {
	res, err := DB.Exec(`DELETE FROM api_tokens WHERE expires_at <= now()`)
	if err != nil {
		return 0, fmt.Errorf("unable to delete expired api tokens: %w", err)
	}
	return res.RowsAffected()
}

// DeleteAPITokensForUser removes every token of the given user.
func DeleteAPITokensForUser(userID int64) error {
	if _, err := DB.Exec(`DELETE FROM api_tokens WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("unable to delete api tokens for user (userID '%d'): %w", userID, err)
	}
	return nil
}
