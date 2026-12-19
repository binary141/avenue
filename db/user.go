package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/binary141/avenue/sdk"
	"github.com/binary141/avenue/shared"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"golang.org/x/crypto/bcrypt"
)

// UserUpdate holds the profile fields UpdateUser may change; a nil field is
// left as is. The password is deliberately absent: use UpdatePassword, so a
// profile edit built from a stale read can never write an old hash back.
type UserUpdate struct {
	Email     *string
	FirstName *string
	LastName  *string
	IsAdmin   *bool
	Quota     *int64
	CanLogin  *bool
}

// pgUniqueViolation is the SQLSTATE Postgres reports for a unique constraint
// violation.
const pgUniqueViolation = "23505"

// ErrEmailTaken is returned when an insert or update collides with another
// account's email address.
var ErrEmailTaken = errors.New("email already exists")

// wrapEmailTaken maps a unique violation to ErrEmailTaken so the
// check-then-insert race in the handlers still ends up as a 409.
func wrapEmailTaken(err error) error {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) && pqErr.Code == pgUniqueViolation {
		return ErrEmailTaken
	}
	return err
}

// userColumns is the column list scanUser reads, including the password hash.
const userColumns = `id, email, COALESCE(first_name,''), COALESCE(last_name,''), password, can_login, is_admin, quota, space_used, created_at`

func scanUser(row *sql.Row) (sdk.User, error) {
	var u sdk.User
	err := row.Scan(&u.ID, &u.Email, &u.FirstName, &u.LastName, &u.Password, &u.CanLogin, &u.IsAdmin, &u.Quota, &u.SpaceUsed, &u.CreatedAt)
	if err != nil {
		return u, fmt.Errorf("unable to scan user: %w", err)
	}
	return u, nil
}

func GetUserByIDStr(idStr string) (sdk.User, error) {
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return sdk.User{}, fmt.Errorf("unable to get user by id str: %w", err)
	}
	return GetUserByID(id)
}

func GetUserByID(id int64) (sdk.User, error) {
	return scanUser(DB.QueryRow(`
		SELECT `+userColumns+`
		FROM users WHERE id = $1 AND deleted_at IS NULL
	`, id))
}

func GetUserByEmail(email string) (sdk.User, error) {
	return scanUser(DB.QueryRow(`
		SELECT `+userColumns+`
		FROM users WHERE lower(email) = lower($1) AND deleted_at IS NULL
		ORDER BY id LIMIT 1
	`, email))
}

func GetUsers() ([]sdk.User, error) {
	rows, err := DB.Query(`
		SELECT id, email, COALESCE(first_name,''), COALESCE(last_name,''), can_login, is_admin, quota, space_used, created_at
		FROM users WHERE deleted_at IS NULL ORDER BY id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("unable to get users: %w", err)
	}
	defer func() { _ = rows.Close() }() // read-only cursor; a close error is not actionable

	users := make([]sdk.User, 0)
	for rows.Next() {
		var u sdk.User
		if err := rows.Scan(&u.ID, &u.Email, &u.FirstName, &u.LastName, &u.CanLogin, &u.IsAdmin, &u.Quota, &u.SpaceUsed, &u.CreatedAt); err != nil {
			return nil, fmt.Errorf("unable to get users: %w", err)
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

func CreateUser(email, password, firstName, lastName string, isAdmin bool) (sdk.User, error) {
	var u sdk.User
	err := DB.QueryRow(`
		INSERT INTO users (email, password, first_name, last_name, can_login, is_admin, created_at, updated_at)
		VALUES ($1, $2, NULLIF($3,''), NULLIF($4,''), true, $5, now(), now())
		RETURNING id, email, COALESCE(first_name,''), COALESCE(last_name,''), password, can_login, is_admin, quota, space_used, created_at
	`, email, password, firstName, lastName, isAdmin).Scan(
		&u.ID, &u.Email, &u.FirstName, &u.LastName, &u.Password, &u.CanLogin, &u.IsAdmin, &u.Quota, &u.SpaceUsed, &u.CreatedAt,
	)
	if err != nil {
		return u, fmt.Errorf("unable to create user: %w", wrapEmailTaken(err))
	}
	return u, nil
}

// UpdateUser applies only the non-nil fields of update to user id and returns
// the refreshed user. Returns sql.ErrNoRows if the user doesn't exist and
// ErrEmailTaken if the new email belongs to another account.
func UpdateUser(id int64, update UserUpdate) (sdk.User, error) {
	u, err := scanUser(DB.QueryRow(`
		UPDATE users
		SET email      = COALESCE($2::text, email),
		    first_name = CASE WHEN $3::text IS NULL THEN first_name ELSE NULLIF($3::text, '') END,
		    last_name  = CASE WHEN $4::text IS NULL THEN last_name ELSE NULLIF($4::text, '') END,
		    is_admin   = COALESCE($5::boolean, is_admin),
		    quota      = COALESCE($6::bigint, quota),
		    can_login  = COALESCE($7::boolean, can_login),
		    updated_at = now()
		WHERE id=$1 AND deleted_at IS NULL
		RETURNING `+userColumns,
		id, update.Email, update.FirstName, update.LastName, update.IsAdmin, update.Quota, update.CanLogin,
	))
	if err != nil {
		return u, fmt.Errorf("unable to update user (id '%d'): %w", id, wrapEmailTaken(err))
	}
	return u, nil
}

// HasOtherAdmins reports whether another admin who can sign in exists. A
// disabled admin can't act, so it doesn't count as one to fall back on.
func HasOtherAdmins(user sdk.User) (bool, error) {
	var exists bool
	err := DB.QueryRow(
		`SELECT EXISTS(SELECT 1 FROM users WHERE is_admin=true AND can_login=true AND id <> $1 AND deleted_at IS NULL)`,
		user.ID,
	).Scan(&exists)
	if err != nil {
		return exists, fmt.Errorf("unable to check for other admins: %w", err)
	}
	return exists, nil
}

func IsUniqueEmail(email string) (bool, error) {
	var count int
	err := DB.QueryRow(`SELECT COUNT(*) FROM users WHERE lower(email)=lower($1) AND deleted_at IS NULL`, email).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("unable to check uniqueness of email '%s': %w", email, err)
	}
	return count == 0, nil
}

// UpdatePassword sets a new (already-hashed) password for the given user.
// UpdatePassword sets the user's (already-hashed) password and, in the same
// statement, deletes their outstanding reset links, which would otherwise
// still let whoever has one replace the new password.
func UpdatePassword(userID int64, hashedPassword string) error {
	_, err := DB.Exec(`
		WITH updated AS (
			UPDATE users SET password=$2, updated_at=now() WHERE id=$1 AND deleted_at IS NULL RETURNING id
		)
		DELETE FROM password_reset_tokens WHERE user_id IN (SELECT id FROM updated)
	`, userID, hashedPassword)
	if err != nil {
		return fmt.Errorf("unable to update password (userID '%d'): %w", userID, err)
	}
	return nil
}

// CreatePasswordResetToken replaces the user's reset tokens with a new one
// and returns it. Only its hash is stored, and only the newest link works.
func CreatePasswordResetToken(userID int64) (string, error) {
	token := uuid.NewString()

	tx, err := DB.Begin()
	if err != nil {
		return "", fmt.Errorf("unable to begin password reset token transaction (userID '%d'): %w", userID, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM password_reset_tokens WHERE user_id = $1`, userID); err != nil {
		return "", fmt.Errorf("unable to delete old password reset tokens (userID '%d'): %w", userID, err)
	}
	if _, err := tx.Exec(
		`INSERT INTO password_reset_tokens (token_hash, user_id) VALUES ($1, $2)`,
		HashToken(token), userID,
	); err != nil {
		return "", fmt.Errorf("unable to create password reset token (userID '%d'): %w", userID, err)
	}

	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("unable to commit password reset token (userID '%d'): %w", userID, err)
	}
	return token, nil
}

// ResetPasswordWithToken validates the token, deletes it and sets the user's
// new (already-hashed) password in one transaction, so a failed password
// update doesn't burn the token. Returns sql.ErrNoRows if the token is not
// found or has expired, along with the user's ID on success.
func ResetPasswordWithToken(token, hashedPassword string) (int64, error) {
	// Tokens are UUIDs, so anything else can't match; skip the query.
	if _, err := uuid.Parse(token); err != nil {
		return 0, sql.ErrNoRows
	}

	tx, err := DB.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var userID int64
	err = tx.QueryRow(
		`DELETE FROM password_reset_tokens WHERE token_hash = $1 AND expires_at > now() RETURNING user_id`,
		HashToken(token),
	).Scan(&userID)
	if err != nil {
		return 0, fmt.Errorf("unable to consume password reset token: %w", err)
	}

	// The password is being replaced, so any other link for it is stale.
	if _, err := tx.Exec(`DELETE FROM password_reset_tokens WHERE user_id = $1`, userID); err != nil {
		return 0, fmt.Errorf("unable to delete other password reset tokens (userID '%d'): %w", userID, err)
	}

	res, err := tx.Exec(
		`UPDATE users SET password=$2, updated_at=now() WHERE id=$1 AND deleted_at IS NULL`,
		userID, hashedPassword,
	)
	if err := requireRowsAffected(res, err); err != nil {
		return 0, fmt.Errorf("unable to set password for reset token (userID '%d'): %w", userID, err)
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("unable to commit password reset (userID '%d'): %w", userID, err)
	}
	return userID, nil
}

func GetUserUsage(id int64) (int64, error) {
	var spaceUsed int64
	err := DB.QueryRow(`SELECT space_used FROM users WHERE id=$1 AND deleted_at IS NULL`, id).Scan(&spaceUsed)
	if err != nil {
		return spaceUsed, fmt.Errorf("unable to get user usage: %w", err)
	}
	return spaceUsed, nil
}

// AddUsageWithinQuota adds delta bytes to userID's usage only if the result
// stays within their quota (0 means unlimited), and returns ErrQuotaExceeded
// otherwise. Checking and adding in one statement means concurrent uploads
// can't each pass a separate check and together overshoot the quota.
func AddUsageWithinQuota(userID int64, delta int64) error {
	res, err := DB.Exec(`
		UPDATE users SET space_used = space_used + $2, updated_at = now()
		WHERE id = $1 AND deleted_at IS NULL
		  AND CASE WHEN quota = 0 THEN true ELSE space_used + $2 <= quota END
	`, userID, delta)
	if err != nil {
		return fmt.Errorf("unable to add usage (userID '%d', delta '%d'): %w", userID, delta, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("unable to add usage (userID '%d', delta '%d'): %w", userID, delta, err)
	}
	if n == 0 {
		return ErrQuotaExceeded
	}
	return nil
}

func UpdateUsage(userID int64, delta int64) error {
	_, err := DB.Exec(`
		UPDATE users SET space_used = GREATEST(0, space_used + $2), updated_at=now() WHERE id=$1 AND deleted_at IS NULL
	`, userID, delta)
	if err != nil {
		return fmt.Errorf("unable to update usage (userID '%d', delta '%d'): %w", userID, delta, err)
	}
	return nil
}

// UpsertRootUser creates the admin account from env vars if it doesn't already exist.
// If ROOT_USER_RESET=true is set, the root user's password is also updated on startup.
func UpsertRootUser() error {
	email, emailErr := requireEnvUnlessDev("ROOT_USER_EMAIL", "root@gmail.com")
	password, passwordErr := requireEnvUnlessDev("ROOT_USER_PASSWORD", "password")
	if err := errors.Join(emailErr, passwordErr); err != nil {
		return fmt.Errorf("root user: %w", err)
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("unable to upsert root user: %w", err)
	}

	var count int
	if err := DB.QueryRow(`SELECT COUNT(*) FROM users WHERE email=$1 AND deleted_at IS NULL`, email).Scan(&count); err != nil {
		return fmt.Errorf("unable to upsert root user: %w", err)
	}

	if count == 0 {
		// users.email is UNIQUE across soft-deleted rows too, so a soft-deleted
		// root account is restored instead of failing the insert.
		_, err = DB.Exec(`
			INSERT INTO users (email, password, can_login, is_admin, created_at, updated_at)
			VALUES ($1, $2, true, true, now(), now())
			ON CONFLICT (email) DO UPDATE
			SET password=EXCLUDED.password, can_login=true, is_admin=true, deleted_at=NULL, updated_at=now()
		`, email, string(hashed))
		if err != nil {
			return fmt.Errorf("unable to upsert root user: %w", err)
		}
		return nil
	}

	if shared.GetEnv("ROOT_USER_RESET", "") == "true" {
		_, err = DB.Exec(`
			UPDATE users SET password=$2, updated_at=now() WHERE email=$1 AND deleted_at IS NULL
		`, email, string(hashed))
		if err != nil {
			return fmt.Errorf("unable to upsert root user: %w", err)
		}
	}

	return nil
}
