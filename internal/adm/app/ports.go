// Package app holds the ADM use cases (operation-log queries, system-config
// read/write) and the ports they need. No SQL, no HTTP, no package state.
package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	iamapp "jufe-algo/internal/iam/app"
)

// UserSummary is IAM's cross-domain public projection. It is an ALIAS, not a
// copy: IAM owns user data, so ADM must not keep a drift-prone duplicate (same
// pattern as ORG's UserSummary).
type UserSummary = iamapp.UserSummary

// UserReader is the ADM-facing IAM directory: batch identity lookup (role +
// display-name snapshots for list rows) plus the name/username candidate search
// shared with sync-job filtering. The request's own operator is not looked up
// here — the platform router puts the resolved principal in the request context.
type UserReader interface {
	GetUsersByIDs(ctx context.Context, userIDs []string) ([]UserSummary, error)
	SearchUsers(ctx context.Context, keyword string, limit int) ([]UserSummary, error)
}

// IDGenerator mints UUIDv7 primary keys (platform/ids in production).
type IDGenerator interface {
	New() (uuid.UUID, error)
}

// OperationLog is one ops.operation_logs row. Detail is the stored JSON object.
type OperationLog struct {
	ID         uuid.UUID
	ActorID    *uuid.UUID
	ActorName  string
	ActorRole  *string
	Action     string
	TargetType *string
	TargetID   *string
	TargetName *string // resolved display name when TargetType == "user"; nil otherwise/unknown
	Detail     json.RawMessage
	RequestID  *string
	CreatedAt  time.Time
}

// OperationLogFilter is the keyset query: every filter is optional and ANDed;
// BeforeCreatedAt/BeforeID form the exclusive (created_at DESC, id DESC) cursor.
type OperationLogFilter struct {
	ActorID         *uuid.UUID
	ActorIDs        []uuid.UUID // resolved candidates for the actor name/username keyword; nil = no keyword filter
	Action          string
	TargetType      string
	TargetID        string
	From            *time.Time
	To              *time.Time
	BeforeCreatedAt *time.Time
	BeforeID        *uuid.UUID
	PageSize        int32
}

// OperationLogRepo is the ADM-owned audit read port.
type OperationLogRepo interface {
	ListOperationLogs(ctx context.Context, filter OperationLogFilter) ([]OperationLog, error)
}

// SystemConfig is one ops.system_configs row with its raw JSON object value.
type SystemConfig struct {
	Key               string
	Value             json.RawMessage
	UpdatedBy         *uuid.UUID
	UpdatedByName     *string // nil when system write or the account no longer exists
	UpdatedByUsername *string
	UpdatedAt         time.Time
}

// SystemConfigSummary is the list projection: keys never carry value.
type SystemConfigSummary struct {
	Key               string
	UpdatedBy         *uuid.UUID
	UpdatedByName     *string
	UpdatedByUsername *string
	UpdatedAt         time.Time
}

// SystemConfigUpsert is the write input (whole-value replacement).
type SystemConfigUpsert struct {
	Key       string
	Value     json.RawMessage
	UpdatedBy *uuid.UUID
}

// SystemConfigRepo is the ADM-owned config port (owner schema: ops).
type SystemConfigRepo interface {
	ListSystemConfigKeys(ctx context.Context) ([]SystemConfigSummary, error)
	GetSystemConfig(ctx context.Context, key string) (SystemConfig, bool, error)
	UpsertSystemConfig(ctx context.Context, in SystemConfigUpsert) (SystemConfig, error)
}
