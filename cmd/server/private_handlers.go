package main

// Private handler composition (附录 H §4-3).
//
// No domain implements the whole generated private interface on its own: each
// domain owns its operations only. Embedding the handler types in one struct
// merges their method sets, so the generator sees a complete StrictServerInterface
// without any domain stubbing operations it does not own (no 501 placeholders).
//
// Two details matter here:
//   - the embedded fields must be POINTERS, because the handler methods have
//     pointer receivers (value embedding would not promote them);
//   - the embedded types must have DIFFERENT names, because Go derives the embedded
//     field name from the type name (two `PrivateHandler`s would collide).
//     ORG exposes `org.PrivateOrgHandler`, CUL `culture.PrivateCultureHandler`,
//     EXP `export.PrivateExportHandler` and OPS `adm.PrivateADMHandler`; CNT owns
//     the plain `PrivateHandler` name, so it gets the local alias below.

import (
	"log/slog"
	"net/http"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/adm"
	"jufe-algo/internal/content"
	"jufe-algo/internal/culture"
	"jufe-algo/internal/export"
	"jufe-algo/internal/iam"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/org"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/task"
	"jufe-algo/internal/team"
)

// contentPrivateHandler is CNT's private handler under a collision-free name.
//
// content.Module exposes it as `content.PrivateHandler`, which would produce a
// second embedded field named PrivateHandler next to IAM's. The alias is the same
// type (identical method set, so promotion and the strict-server assertion both
// work); only the Go field name differs.
type contentPrivateHandler = content.PrivateHandler

// privateHandlers is the merged private surface of every implemented domain
// (IAM / ORG / OJD / OJI / TASK / TEAM / CUL / CNT / EXP / ADM-OPS). Each domain
// contributes only its own operations; the union is what satisfies the generated
// StrictServerInterface.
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
	// CNT slice (08 §2.14): bulletins, conversations and broadcasts.
	*contentPrivateHandler
	// CUL slice (08 §2.17): culture articles, assets, honors.
	*culture.PrivateCultureHandler
	// EXP slice (08 §2.15): export jobs.
	*export.PrivateExportHandler
	// OPS slice (08 §2.13): operation logs + system configs.
	*adm.PrivateADMHandler
}

// newPrivateHandler mounts the merged surface with problem+json error mapping
// (H §10 #28: the generator's default handlers write text/plain).
func newPrivateHandler(handlers privateHandlers, logger *slog.Logger) http.Handler {
	options := privateapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
	}
	// HandlerWithOptions (not the generated Handler shortcut): path/query/header
	// binding failures leave through StdHTTPServerOptions.ErrorHandlerFunc, so the
	// default text/plain has to be replaced here (see request_errors.go).
	//
	// The outer guard rejects removed/unknown JSON members before decoding; the
	// runtime binder would otherwise ignore them (PATCH /api/users/{id}).
	return rejectUndeclaredRosterFields(rejectUnknownUserPatchFields(
		privateapi.HandlerWithOptions(privateapi.NewStrictHandlerWithOptions(handlers, nil, options),
			privateapi.StdHTTPServerOptions{ErrorHandlerFunc: privateRequestErrorEncoder()})))
}
