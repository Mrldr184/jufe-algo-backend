package domain

import "time"

// Status is export.export_jobs.status (《接口怎么走》 export_job state machine).
type Status string

// Status values from the database CHECK constraint.
const (
	StatusQueued    Status = "QUEUED"
	StatusRunning   Status = "RUNNING"
	StatusSucceeded Status = "SUCCEEDED"
	StatusFailed    Status = "FAILED"
)

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	switch s {
	case StatusQueued, StatusRunning, StatusSucceeded, StatusFailed:
		return true
	default:
		return false
	}
}

// InFlight reports QUEUED/RUNNING (the rows that block a second export).
func (s Status) InFlight() bool { return s == StatusQueued || s == StatusRunning }

// Terminal reports SUCCEEDED/FAILED; terminal states never transition again.
func (s Status) Terminal() bool { return s == StatusSucceeded || s == StatusFailed }

// CanTransition encodes the only legal edges: QUEUED->RUNNING,
// RUNNING->SUCCEEDED, RUNNING->FAILED.
func CanTransition(from, to Status) bool {
	switch from {
	case StatusQueued:
		return to == StatusRunning
	case StatusRunning:
		return to == StatusSucceeded || to == StatusFailed
	default:
		return false
	}
}

// ExpiresAt is the download deadline of a terminal job (finished_at + 24h).
func ExpiresAt(finishedAt time.Time) time.Time { return finishedAt.Add(FileTTL) }

// FileExpired reports whether the 24h download window has passed. A nil expiry
// belongs to a non-terminal job and is therefore not downloadable either.
func FileExpired(expiresAt *time.Time, now time.Time) bool {
	return expiresAt == nil || !now.Before(*expiresAt)
}

// Downloadable is the contract's computed flag: SUCCEEDED and still inside the
// download window. The caller additionally checks that the file exists on disk.
func Downloadable(status Status, expiresAt *time.Time, now time.Time) bool {
	return status == StatusSucceeded && !FileExpired(expiresAt, now)
}

// DownloadPrecondition maps a job's state to the download contract:
//   - QUEUED/RUNNING -> 409 FAILED_PRECONDITION (not ready)
//   - FAILED         -> 409 FAILED_PRECONDITION (no file will ever exist)
//   - expired        -> 410 GONE
//   - SUCCEEDED      -> nil
func DownloadPrecondition(status Status, expiresAt *time.Time, now time.Time) error {
	if status == StatusQueued || status == StatusRunning || status == StatusFailed {
		return ErrNotReady()
	}
	if FileExpired(expiresAt, now) {
		return ErrExpired()
	}
	return nil
}

// RetentionElapsed reports whether a terminal job row itself may be deleted
// (30 days after the file window, 《数据长什么样》).
func RetentionElapsed(expiresAt *time.Time, now time.Time) bool {
	if expiresAt == nil {
		return false
	}
	return !now.Before(expiresAt.Add(JobRetention))
}
