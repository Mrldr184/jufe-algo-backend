package main

// Private handler composition (附录 H §4-3).
//
// Neither IAM nor ORG implements the whole generated private interface on its own:
// each domain owns its operations only. Embedding both types in one struct merges
// their method sets, so the generator sees a complete StrictServerInterface without
// any domain stubbing methods it does not own (no 501 placeholders).

import (
	"log/slog"
	"net/http"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/iam"
	"jufe-algo/internal/org"
	"jufe-algo/internal/platform/httpapi"
)

// privateHandlers is the merged IAM + ORG private surface.
type privateHandlers struct {
	iam.PrivateHandler
	org.PrivateHandler
}

// newPrivateHandler mounts the merged surface with problem+json error mapping
// (H §10 #28: the generator's default handlers write text/plain).
func newPrivateHandler(handlers privateHandlers, logger *slog.Logger) http.Handler {
	options := privateapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
	}
	return privateapi.Handler(privateapi.NewStrictHandlerWithOptions(handlers, nil, options))
}
