package repo

import (
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/task/internal/domain"
)

// mapError translates a PostgreSQL unique/foreign-key violation into a domain
// error so use cases can decide 409/422 without importing pgx.
//
// 23505 unique_violation -> ALREADY_EXISTS
// 23503 foreign_key_violation -> FAILED_PRECONDITION
func mapError(err error, op string) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return domain.AlreadyExists("数据已存在（%s）", op)
		case "23503":
			return domain.FailedPrecondition("引用的数据不存在（%s）", op)
		}
	}
	return fmt.Errorf("task: %s: %w", op, err)
}
