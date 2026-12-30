// Package workspace owns the optional personal workspace. Monitoring never depends on it.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/forlwow/labherd/migrations"
)

// Store connects lazily so a database outage cannot block the public server.
type Store struct {
	db         *pgxpool.Pool
	sessionTTL time.Duration
	previewTTL time.Duration
}

// Browser cookies and the database use the same precision. Never silently
// truncate a configured limit to zero, which disables expiry.
func parseTTL(name, value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d < 0 || d%time.Second != 0 {
		return 0, fmt.Errorf("%s must be zero or a positive duration in whole seconds", name)
	}
	return d, nil
}

// Open parses the workspace configuration without contacting PostgreSQL.
func Open(url, sessionLimit, previewLimit string) (*Store, error) {
	if strings.TrimSpace(url) == "" {
		return nil, errors.New("set LABHERD_DATABASE_URL to enable the workspace")
	}
	sessionTTL, err := parseTTL("LABHERD_SESSION_TTL", sessionLimit)
	if err != nil {
		return nil, err
	}
	previewTTL, err := parseTTL("LABHERD_PREVIEW_TTL", previewLimit)
	if err != nil {
		return nil, err
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// pgx 解析错误可能包含整个连接字符串。
		return nil, errors.New("invalid LABHERD_DATABASE_URL")
	}
	cfg.MaxConns = 6
	cfg.MinConns, cfg.MinIdleConns = 0, 0
	cfg.ConnConfig.ConnectTimeout = 2 * time.Second
	db, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		return nil, errors.New("cannot configure workspace connection pool")
	}
	return &Store{db: db, sessionTTL: sessionTTL, previewTTL: previewTTL}, nil
}

// Close releases database connections.
func (s *Store) Close() { s.db.Close() }

func errorKind(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return fmt.Sprintf("%T", err)
}

const (
	roleUser         = "user"
	roleViewer       = "viewer"
	hashCost         = 12
	maxPasswordBytes = 72 // bcrypt limits passwords by byte length.
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,47}$`)

func validPassword(password string) bool {
	return len(password) <= maxPasswordBytes && strings.TrimSpace(password) != "" &&
		!strings.ContainsAny(password, "\r\n\x00")
}

// Admin executes a local maintenance command. Passwords are read from stdin only.
func (s *Store) Admin(ctx context.Context, action, username, role string, input io.Reader) error {
	if action == "migrate" {
		return migrations.Apply(ctx, s.db)
	}
	if !usernamePattern.MatchString(username) {
		return errors.New("invalid username (use 1-48 letters, digits, _, . or -)")
	}
	var hash []byte
	switch action {
	case "create-user", "reset-password":
		if role != roleUser && role != roleViewer {
			return errors.New("role must be user or viewer")
		}
		// Allow a trailing CRLF and read one extra byte to detect overflow.
		password, err := io.ReadAll(io.LimitReader(input, maxPasswordBytes+3))
		if err != nil {
			return fmt.Errorf("read password: %w", err)
		}
		line := strings.TrimSuffix(strings.TrimSuffix(string(password), "\n"), "\r")
		if !validPassword(line) {
			return fmt.Errorf("expected a single non-blank password of at most %d bytes on stdin", maxPasswordBytes)
		}
		hash, err = bcrypt.GenerateFromPassword([]byte(line), hashCost)
		if err != nil {
			return fmt.Errorf("hash password: %w", err)
		}
	case "disable-user", "enable-user", "grant-admin", "revoke-admin":
	default:
		return errors.New("unknown workspace action")
	}
	if action == "create-user" {
		_, err := s.db.Exec(ctx, "INSERT INTO users (username, role, password_hash) VALUES ($1,$2,$3)", username, role, hash)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return errDuplicateUser
		}
		return err
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var id string
		var err error
		switch action {
		case "grant-admin", "revoke-admin":
			err = tx.QueryRow(ctx, `UPDATE users SET is_admin=$2,updated_at=now()
 WHERE username=$1 AND role='user' RETURNING id`, username, action == "grant-admin").Scan(&id)
		case "reset-password":
			err = tx.QueryRow(ctx, `UPDATE users SET password_hash=$2, updated_at=now()
			    WHERE username=$1 RETURNING id`, username, hash).Scan(&id)
		default:
			err = tx.QueryRow(ctx, `UPDATE users SET disabled=$2, updated_at=now()
			    WHERE username=$1 RETURNING id`, username, action == "disable-user").Scan(&id)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return errors.New("unknown user")
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM sessions WHERE user_id=$1", id)
		return err
	})
}
