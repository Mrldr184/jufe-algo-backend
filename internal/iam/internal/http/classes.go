package http

// Class references for the user-detail contract (private.yaml#ClassRef).
//
// IAM must not import ORG (ORG already imports IAM's app), so the composition
// root injects a narrow adapter over ORG's Reader. Only id + name are exposed:
// the detail page needs a label and a link, nothing else.

import "context"

// ClassRef is one class shown on a user profile.
type ClassRef struct {
	ID   string
	Name string
}

// ClassDirectory resolves a user's current classes.
type ClassDirectory interface {
	GetUserClasses(ctx context.Context, userID string) (admin, elective *ClassRef, err error)
}
