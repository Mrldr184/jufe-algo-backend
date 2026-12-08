package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// storeTimeout bounds a single store round-trip so a stalled database cannot
// hang request handling (scs Store methods carry no context).
const storeTimeout = 3 * time.Second

// Querier is the subset of *pgxpool.Pool the store needs; a fake satisfies it in tests.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// TokenHash is the platform.sessions primary key: SHA-256 hex of the cookie token.
//
// 07 §3.1: 只存 token_hash，不存明文；scs 的 HashTokenInStore 用的是 base64，
// 与本表的 hex 口径不同，因此保持它关闭、由 Store 自己哈希（契约以 07 为准）。
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Store is the scs.Store implementation backed by platform.sessions (附录 I §10:
// 窄实现 Delete/Find/Commit + 每分钟清理，不扩展成通用会话框架).
type Store struct {
	db Querier
}

// NewStore builds the PostgreSQL session store.
func NewStore(db Querier) *Store { return &Store{db: db} }

// Delete removes the session row. Deleting a missing token is a no-op (scs contract).
func (s *Store) Delete(token string) error {
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	if _, err := s.db.Exec(ctx, "DELETE FROM platform.sessions WHERE token_hash = $1", TokenHash(token)); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// Find returns the stored session data. Missing or expired sessions report
// (nil, false, nil) as required by scs.
func (s *Store) Find(token string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	var data []byte
	err := s.db.QueryRow(ctx,
		"SELECT data FROM platform.sessions WHERE token_hash = $1 AND expiry > now()",
		TokenHash(token),
	).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("find session: %w", err)
	}
	return data, true, nil
}

// Commit upserts session data with an absolute expiry.
func (s *Store) Commit(token string, data []byte, expiry time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	_, err := s.db.Exec(ctx,
		"INSERT INTO platform.sessions (token_hash, data, expiry) VALUES ($1, $2, $3) "+
			"ON CONFLICT (token_hash) DO UPDATE SET data = EXCLUDED.data, expiry = EXCLUDED.expiry",
		TokenHash(token), data, expiry)
	if err != nil {
		return fmt.Errorf("commit session: %w", err)
	}
	return nil
}

// DeleteExpired removes rows past their absolute expiry and reports how many went.
func (s *Store) DeleteExpired(ctx context.Context) (int64, error) {
	tag, err := s.db.Exec(ctx, "DELETE FROM platform.sessions WHERE expiry < now()")
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}
