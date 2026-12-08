package repo

import (
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/content/internal/domain"
)

// mapError translates a PostgreSQL foreign-key violation into a domain error so
// use cases can render 404 without importing pgx. Other failures stay wrapped
// infrastructure errors (500 at the boundary).
func mapError(err error, op string) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return domain.NotFound("引用的数据不存在。")
	}
	return fmt.Errorf("content: %s: %w", op, err)
}
