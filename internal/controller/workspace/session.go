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
	ID        string    `json:"id"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	ExpiresAt time.Time `json:"expires_at"`
}

var errUnauthorized = errors.New("invalid credentials or session")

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
		if err := tx.QueryRow(ctx, `SELECT id, username, role FROM users
		    WHERE username=$1 AND password_hash=$2 AND NOT disabled FOR UPDATE`, name, hash).
			Scan(&user.ID, &user.Username, &user.Role); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= now() OR id IN
		    (SELECT id FROM sessions WHERE user_id=$1 ORDER BY created_at DESC OFFSET 7)`, user.ID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO sessions (user_id, token_hash, expires_at)
		    VALUES ($1,$2,now()+interval '12 hours') RETURNING expires_at`, user.ID, digest(token)).Scan(&user.ExpiresAt)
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
	err := s.db.QueryRow(ctx, `SELECT u.id, u.username, u.role, s.expires_at
	    FROM sessions s JOIN users u ON u.id=s.user_id
	    WHERE token_hash=$1 AND expires_at>now() AND NOT u.disabled`, digest(token)).
		Scan(&user.ID, &user.Username, &user.Role, &user.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errUnauthorized
	}
	return user, err
}

func (s *Store) logout(ctx context.Context, token string) error {
	_, err := s.db.Exec(ctx, "DELETE FROM sessions WHERE token_hash=$1", digest(token))
	return err
}
