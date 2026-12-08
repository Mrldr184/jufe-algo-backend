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
	"jufe-algo/internal/task"
	"jufe-algo/internal/team"
)

// privateHandlers is the merged private surface of every implemented domain
// (IAM / ORG / OJD / OJI / TASK / TEAM). Each domain contributes only its own
// operations; the union is what satisfies the generated StrictServerInterface.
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
	// OJI plugin authorizations (08 §2.8): the last private slice that used to answer
	// 503 through the temporary adapter. The adapter is gone as of W3d slice A.
	*oji.PrivateOJIEventHandler
	// TASK (08 §2.11) and TEAM (08 §2.12): W4. Both expose their own handler type so
	// the embedded field names stay unique (PrivateTaskHandler / PrivateTeamHandler);
	// the 15+10 operations they own are listed in test/arch/wiring_test.go's gate.
	*task.PrivateTaskHandler
	*team.PrivateTeamHandler
	// OJI contest matrix (08 §2.16-3): the endpoint moved here from OJD, which now
	// only exposes the ContestAggregateReader.
	*oji.PrivateOJIMatrixHandler
}

// newPrivateHandler mounts the merged surface with problem+json error mapping
// (H §10 #28: the generator's default handlers write text/plain).
func newPrivateHandler(handlers privateHandlers, logger *slog.Logger) http.Handler {
	options := privateapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
	}
	return privateapi.HandlerWithOptions(
		privateapi.NewStrictHandlerWithOptions(handlers, nil, options),
		privateapi.StdHTTPServerOptions{ErrorHandlerFunc: httpapi.RequestErrorEncoder()},
	)
}
