package db

import (
	"database/sql"
	"fmt"
	"strconv"

	"avenue/backend/sdk"
	"avenue/backend/shared"

	"golang.org/x/crypto/bcrypt"
)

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
		FROM users WHERE email = $1 AND deleted_at IS NULL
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
	defer rows.Close()

	var users []sdk.User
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
		return u, fmt.Errorf("unable to create user: %w", err)
	}
	return u, nil
}

func UpdateUser(user sdk.User) (sdk.User, error) {
	_, err := DB.Exec(`
		UPDATE users
		SET is_admin=$2, first_name=NULLIF($3,''), last_name=NULLIF($4,''),
		    email=$5, password=$6, can_login=$7, quota=$8, updated_at=now()
		WHERE id=$1 AND deleted_at IS NULL
	`, user.ID, user.IsAdmin, user.FirstName, user.LastName, user.Email, user.Password, user.CanLogin, user.Quota)
	if err != nil {
		return user, fmt.Errorf("unable to update user: %w", err)
	}
	return user, nil
}

func HasOtherAdmins(user sdk.User) (bool, error) {
	var exists bool
	err := DB.QueryRow(
		`SELECT EXISTS(SELECT 1 FROM users WHERE is_admin=true AND id <> $1 AND deleted_at IS NULL)`,
		user.ID,
	).Scan(&exists)
	if err != nil {
		return exists, fmt.Errorf("unable to check for other admins: %w", err)
	}
	return exists, nil
}

func IsUniqueEmail(email string) (bool, error) {
	var count int
	err := DB.QueryRow(`SELECT COUNT(*) FROM users WHERE email=$1 AND deleted_at IS NULL`, email).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("unable to check uniqueness of email '%s': %w", email, err)
	}
	return count == 0, nil
}

// UpdatePassword sets a new (already-hashed) password for the given user.
func UpdatePassword(userID int64, hashedPassword string) error {
	_, err := DB.Exec(
		`UPDATE users SET password=$2, updated_at=now() WHERE id=$1 AND deleted_at IS NULL`,
		userID, hashedPassword,
	)
	if err != nil {
		return fmt.Errorf("unable to update password (userID '%d'): %w", userID, err)
	}
	return nil
}

// CreatePasswordResetToken inserts a new password reset token for the user and returns the token UUID string.
func CreatePasswordResetToken(userID int64) (string, error) {
	var token string
	err := DB.QueryRow(
		`INSERT INTO password_reset_tokens (user_id) VALUES ($1) RETURNING token::text`,
		userID,
	).Scan(&token)
	if err != nil {
		return token, fmt.Errorf("unable to create password reset token: %w", err)
	}
	return token, nil
}

// ConsumePasswordResetToken validates the token, deletes it, and returns the associated user ID.
// Returns an error if the token is not found or has expired.
func ConsumePasswordResetToken(token string) (int64, error) {
	var userID int64
	err := DB.QueryRow(
		`DELETE FROM password_reset_tokens WHERE token = $1 AND expires_at > now() RETURNING user_id`,
		token,
	).Scan(&userID)
	if err != nil {
		return userID, fmt.Errorf("unable to consume password reset token: %w", err)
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

func UpdateUsage(userID int64, delta int64) error {
	_, err := DB.Exec(`
		UPDATE users SET space_used = GREATEST(0, space_used + $2), updated_at=now() WHERE id=$1
	`, userID, delta)
	if err != nil {
		return fmt.Errorf("unable to update usage (userID '%d', delta '%d'): %w", userID, delta, err)
	}
	return nil
}

// UpsertRootUser creates the admin account from env vars if it doesn't already exist.
// If ROOT_USER_RESET=true is set, the root user's password is also updated on startup.
func UpsertRootUser() error {
	email := shared.GetEnv("ROOT_USER_EMAIL", "root@gmail.com")
	password := shared.GetEnv("ROOT_USER_PASSWORD", "password")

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
		return nil
	}

	return nil
}
