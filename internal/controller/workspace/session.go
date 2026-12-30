package workspace

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

// Session contains public account information, never credentials or session tokens.
type Session struct {
	Admin     bool       `json:"admin,omitempty"`
	ID        string     `json:"id"`
	Username  string     `json:"username"`
	Role      string     `json:"role"`
	ExpiresAt *time.Time `json:"expires_at"` // nil for sessions without an expiry.
}

var errUnauthorized = errors.New("invalid credentials or session")

// Keep the existing NOT NULL column and rc.10 rollback compatible. The old
// Controller scans time.Time directly and cannot decode PostgreSQL infinity.
// Leave room for local offsets so older JSON encoders stay within year 9999.
// The API exposes this sentinel as null, and the browser gets a persistent cookie.
var persistentExpiry = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// 使用不存在的账号登录时也执行一次同等成本的密码校验。
var dummyHash = sync.OnceValues(func() ([]byte, error) {
	return bcrypt.GenerateFromPassword([]byte(rand.Text()), hashCost)
})

func digest(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func (s *Store) login(ctx context.Context, name, password string) (Session, string, error) {
	var hash []byte
	err := s.db.QueryRow(ctx, "SELECT password_hash FROM users WHERE username=$1 AND NOT disabled", name).Scan(&hash)
	missing := errors.Is(err, pgx.ErrNoRows)
	if missing {
		hash, err = dummyHash()
	}
	if err != nil {
		return Session{}, "", err
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(password)) != nil || missing {
		return Session{}, "", errUnauthorized
	}
	var raw [32]byte
	rand.Read(raw[:])
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	var user Session
	// 验密后再次检查账号并锁定，保证与停用、改密及撤销会话串行。
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id, username, role, is_admin FROM users
		    WHERE username=$1 AND password_hash=$2 AND NOT disabled FOR UPDATE`, name, hash).
			Scan(&user.ID, &user.Username, &user.Role, &user.Admin); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= now() OR id IN
		    (SELECT id FROM sessions WHERE user_id=$1 ORDER BY created_at DESC OFFSET 7)`, user.ID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO sessions (user_id, token_hash, expires_at)
		    VALUES ($1,$2,CASE WHEN $3::bigint=0 THEN $4::timestamptz ELSE now()+$3*interval '1 second' END)
		    RETURNING NULLIF(expires_at,$4)`, user.ID, digest(token), int64(s.sessionTTL/time.Second), persistentExpiry).Scan(&user.ExpiresAt)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = errUnauthorized
	}
	if err != nil {
		return Session{}, "", err
	}
	return user, token, nil
}

func (s *Store) session(ctx context.Context, token string) (Session, error) {
	var user Session
	err := s.db.QueryRow(ctx, `SELECT u.id, u.username, u.role, u.is_admin, NULLIF(s.expires_at,$2)
	    FROM sessions s JOIN users u ON u.id=s.user_id
	    WHERE token_hash=$1 AND expires_at>now() AND NOT u.disabled`, digest(token), persistentExpiry).
		Scan(&user.ID, &user.Username, &user.Role, &user.Admin, &user.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errUnauthorized
	}
	return user, err
}

func (s *Store) logout(ctx context.Context, token string) error {
	_, err := s.db.Exec(ctx, "DELETE FROM sessions WHERE token_hash=$1", digest(token))
	return err
}
