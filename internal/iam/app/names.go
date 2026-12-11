package app

// Roster name projection (00 D14 / §3.2): the ADMIN roster is the single source
// of display names. ORG calls this inside its import transaction, after mapping
// student numbers to claimed accounts; ELECTIVE imports never call it.
//
// There is deliberately no per-user "rename" API: a name can only change through
// an ADMIN roster import.

import "context"

// UserNameWriter is the repo-side port for the batch rename.
type UserNameWriter interface {
	UpdateNames(ctx context.Context, updates map[string]string) (int64, error)
}

// NameSyncer implements ORG's cross-domain UserNameSyncer port.
type NameSyncer struct {
	writer UserNameWriter
}

// NewNameSyncer wires the roster name projection.
func NewNameSyncer(writer UserNameWriter) *NameSyncer {
	return &NameSyncer{writer: writer}
}

// SyncNamesFromRoster sets each claimed account's name from the ADMIN roster.
//
// The map is userID -> roster name. It joins the caller's transaction (the repo
// resolves the ambient tx), so a failed import also rolls the names back.
func (s *NameSyncer) SyncNamesFromRoster(ctx context.Context, updates map[string]string) error {
	if len(updates) == 0 {
		return nil
	}
	_, err := s.writer.UpdateNames(ctx, updates)
	return err
}
