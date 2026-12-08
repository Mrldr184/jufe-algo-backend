package main

// claimRegistrarFunc adapts a function to IAM's claim-registration port.
//
// It exists to break the IAM <-> ORG construction cycle: the composition root needs
// ORG's claim use case inside IAM's constructor, while ORG needs IAM's registration
// use case inside its own constructor. A function value lets serve.go assign the
// ORG module right after construction, before any request is served.

import (
	"context"

	"jufe-algo/internal/iam/app"
)

type claimRegistrarFunc func(ctx context.Context, input app.StudentRegistration) (app.User, error)

// RegisterClaim implements the IAM claim port.
func (f claimRegistrarFunc) RegisterClaim(ctx context.Context, input app.StudentRegistration) (app.User, error) {
	return f(ctx, input)
}
