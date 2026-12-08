package main

// Private handler composition (附录 H §4-3).
//
// Neither IAM nor ORG implements the whole generated private interface on its own:
// each domain owns its operations only. Embedding both handler types in one struct
// merges their method sets, so the generator sees a complete StrictServerInterface
// without any domain stubbing operations it does not own (no 501 placeholders).
//
// Two details matter here:
//   - the embedded fields must be POINTERS, because the handler methods have
//     pointer receivers (value embedding would not promote them);
//   - the two types must have DIFFERENT names, because Go derives the embedded
//     field name from the type name (two `PrivateHandler`s would collide).
//     ORG therefore exposes its type as `org.PrivateOrgHandler`.

import (
	"log/slog"
	"net/http"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/iam"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/org"
	"jufe-algo/internal/platform/httpapi"
)

// privateHandlers is the merged IAM + ORG private surface.
type privateHandlers struct {
	*iam.PrivateHandler
	*org.PrivateOrgHandler
	*ojdata.PrivateOJDHandler
	// Achievements is a separate OJD handler type (contract-first split); embedding it
	// here is what makes the merged method set complete for GET /api/achievements.
	*ojdata.AchievementOJDHandler
	// OJI binding slice (08 §2.6): platform accounts. Distinct type name, pointer embed.
	*oji.PrivateOJIBindingHandler
	// OJI sync-job slice (08 §2.7): POST/GET /api/sync-jobs. Same wrapper pattern.
	*oji.PrivateOJISyncJobHandler
	// OJD class/team statistics are separate handler types (same contract-first split).
	*ojdata.ClassStatsOJDHandler
	*ojdata.TeamStatsOJDHandler
	// W3 transitional: plugin authorizations are contract-only for now and answer 503
	// (private_unimplemented.go). Remove this field when the plugin slice lands.
	*unimplementedPrivate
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
