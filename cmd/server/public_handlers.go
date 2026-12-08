package main

// Public handler composition, mirroring the private tree (附录 H §4-3).
//
// The public contract has two implementers: IAM (auth session, registration, password)
// and the plugin surface (claim/token/sync, owned by OJI). IAM only asserts its own
// narrow operation set, so the composition root merges both method sets here instead of
// forcing either domain to stub the other's operations.

import (
	"log/slog"
	"net/http"

	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/iam"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/platform/httpapi"
)

// publicHandlers is the merged public surface.
type publicHandlers struct {
	*iam.PublicHandler
	// OJI plugin slice A (08 §2.8): claim + token are implemented; the three sync-session
	// operations stay on the temporary adapter until slice B lands.
	*oji.PublicOJIEventHandler
	*unimplementedPublicPlugin
}

// newPublicHandler builds the generated public handler with problem+json error mapping
// (H §10 #28: the generator default writes text/plain).
func newPublicHandler(handlers publicHandlers, logger *slog.Logger) http.Handler {
	options := publicapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
	}
	return publicapi.Handler(publicapi.NewStrictHandlerWithOptions(handlers, nil, options))
}
