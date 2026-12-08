package repo

import (
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"

	"jufe-algo/internal/team/internal/domain"
)

// uniqueMessage lets each repository method state the business meaning of its
// unique index (team name vs. one-team-per-user vs. duplicate application).
func uniqueMessage(err error, message string) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return domain.AlreadyExists("%s", message)
		case "23503":
			return domain.FailedPrecondition("引用的数据不存在，请刷新后重试。")
		case "23514":
			return domain.Unprocessable("数据不满足约束。")
		}
	}
	return fmt.Errorf("team: %s: %w", message, err)
}
