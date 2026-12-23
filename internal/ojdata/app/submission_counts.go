package app

// PlatformSubmissionCounter is OJD's read-only current-submission count per platform
// (《用户与登录》): the unbind confirmation numbers use the same ojdata.submissions rows
// the purger deletes. OJI declares its own consumer-owned port with the same shape and
// cmd/server injects this service, so OJI never reads the ojdata schema directly.

import "context"

// SubmissionCountReader is the persistence port behind SubmissionCountService.
type SubmissionCountReader interface {
	PlatformSubmissionCounts(ctx context.Context, userID string) (map[string]int64, error)
}

// SubmissionCountService adapts the OJD repository to the cross-domain count port.
type SubmissionCountService struct {
	reader SubmissionCountReader
}

// NewSubmissionCountService builds the count service around its read port.
func NewSubmissionCountService(reader SubmissionCountReader) *SubmissionCountService {
	return &SubmissionCountService{reader: reader}
}

// PlatformSubmissionCounts returns platform -> current submission row count. Platforms
// with zero rows are absent from the map (callers treat a missing key as 0).
func (s *SubmissionCountService) PlatformSubmissionCounts(ctx context.Context, userID string) (map[string]int64, error) {
	return s.reader.PlatformSubmissionCounts(ctx, userID)
}
