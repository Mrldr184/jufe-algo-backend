package http

// Public OJ account references for the user-detail contract (private.yaml#UserOJAccount).
//
// IAM must not import OJI (OJI already imports IAM's app), so the composition root
// injects a narrow adapter over OJI's Reader. Only platform + username cross the
// seam: the profile page builds OJ user-page links from those two values, and sync
// state, binding versions and error details stay inside OJI.

import "context"

// OJAccountRef is one public OJ account shown on a user profile.
type OJAccountRef struct {
	Platform string
	Username string
}

// OJAccountDirectory resolves a user's bound OJ accounts ordered by platform.
type OJAccountDirectory interface {
	ListUserOJAccounts(ctx context.Context, userID string) ([]OJAccountRef, error)
}
