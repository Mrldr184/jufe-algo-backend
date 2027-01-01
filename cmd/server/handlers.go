package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	privateapi "jufe-algo/api/gen/go/private"
	publicapi "jufe-algo/api/gen/go/public"
	"jufe-algo/internal/adm"
	"jufe-algo/internal/content"
	"jufe-algo/internal/culture"
	"jufe-algo/internal/export"
	"jufe-algo/internal/iam"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/org"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/task"
	"jufe-algo/internal/team"
)

// Private handler composition (《本地跑起来》).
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
	// OJI binding slice (《用户与登录》): platform accounts. Distinct type name, pointer embed.
	*oji.PrivateOJIBindingHandler
	// OJI sync-job slice (《数据从哪里来》): POST/GET /api/sync-jobs. Same wrapper pattern.
	*oji.PrivateOJISyncJobHandler
	// OJD class/team statistics are separate handler types (same contract-first split).
	*ojdata.ClassStatsOJDHandler
	*ojdata.TeamStatsOJDHandler
	// OJI plugin authorizations (《数据从哪里来》): claim/token and sync-session operations.
	*oji.PrivateOJIEventHandler
	// TASK (《任务》) and TEAM (《团队》). Both expose their own handler type so
	// the embedded field names stay unique (PrivateTaskHandler / PrivateTeamHandler);
	// the 15+10 operations they own are listed in test/arch/wiring_test.go's gate.
	*task.PrivateTaskHandler
	*team.PrivateTeamHandler
	// OJI contest matrix (《数据从哪里来》): the endpoint moved here from OJD, which now
	// only exposes the ContestAggregateReader.
	*oji.PrivateOJIMatrixHandler
	// CNT slice (《文化与公告》): bulletins, conversations and broadcasts.
	*contentPrivateHandler
	// CUL slice (《部署与运维》): culture articles, assets, honors.
	*culture.PrivateCultureHandler
	// EXP slice (《导出》): export jobs.
	*export.PrivateExportHandler
	// OPS slice (《文化与公告》): operation logs + system configs.
	*adm.PrivateADMHandler
}

// newPrivateHandler mounts the merged surface with problem+json error mapping
// (《本地跑起来》 #28: the generator's default handlers write text/plain).
func newPrivateHandler(handlers privateHandlers, logger *slog.Logger) http.Handler {
	options := privateapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
	}
	// HandlerWithOptions (not the generated Handler shortcut): path/query/header
	// binding failures leave through StdHTTPServerOptions.ErrorHandlerFunc, so the
	// default text/plain has to be replaced here (see privateRequestErrorEncoder below). The strict
	// body guards (roster fields here, PATCH /api/users in IAM's StrictUserPatch) sit
	// around this handler: the runtime binder would otherwise ignore unknown members.
	return rejectUndeclaredRosterFields(
		privateapi.HandlerWithOptions(privateapi.NewStrictHandlerWithOptions(handlers, nil, options),
			privateapi.StdHTTPServerOptions{ErrorHandlerFunc: privateRequestErrorEncoder()}))
}

// Public handler composition, mirroring the private tree (《本地跑起来》).
//
// The public contract has two implementers: IAM (auth session, registration, password)
// and the plugin surface (claim/token/sync, owned by OJI). IAM only asserts its own
// narrow operation set, so the composition root merges both method sets here instead of
// forcing either domain to stub the other's operations.

// publicHandlers is the merged public surface. OJI owns all five anonymous plugin
// operations: claim + token and the three sync-session operations.
type publicHandlers struct {
	*iam.PublicHandler
	*oji.PublicOJIEventHandler
}

// newPublicHandler builds the generated public handler with problem+json error mapping
// (《本地跑起来》 #28: the generator default writes text/plain).
func newPublicHandler(handlers publicHandlers, logger *slog.Logger) http.Handler {
	options := publicapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpapi.RequestErrorEncoder(),
		ResponseErrorHandlerFunc: httpapi.ErrorEncoder(logger),
	}
	return publicapi.HandlerWithOptions(
		publicapi.NewStrictHandlerWithOptions(handlers, nil, options),
		publicapi.StdHTTPServerOptions{ErrorHandlerFunc: httpapi.RequestErrorEncoder()},
	)
}

// Generated-router request error mapping (《统计怎么算》: every 4xx is problem+json).
//
// oapi-codegen reports request failures through two different hooks:
//   - body decoding  -> StrictHTTPServerOptions.RequestErrorHandlerFunc, which
//     newPrivateHandler already maps through httpapi.RequestErrorEncoder;
//   - path/query/header binding -> the router wrapper's StdHTTPServerOptions.
//     ErrorHandlerFunc, whose generated DEFAULT is http.Error (text/plain).
//
// privateapi.Handler() keeps that default, so an invalid UUID path parameter or a
// missing Idempotency-Key header answered "400 text/plain" while the contract says
// problem+json. The composition root therefore builds the mux with
// HandlerWithOptions and this encoder.

// privateRequestErrorEncoder renders generated binding failures as 400 problem+json
// with the contract's INVALID_ARGUMENT code.
func privateRequestErrorEncoder() func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		problem.Write(w, r, problem.FromError(problem.ErrInvalid(requestErrorDetail(err))))
	}
}

// requestErrorDetail names the offending parameter. The raw value is never echoed:
// it is attacker-controlled and must not reach the response body or the logs.
func requestErrorDetail(err error) string {
	var invalid *privateapi.InvalidParamFormatError
	if errors.As(err, &invalid) {
		return fmt.Sprintf("参数 %s 格式不正确。", invalid.ParamName)
	}
	var requiredHeader *privateapi.RequiredHeaderError
	if errors.As(err, &requiredHeader) {
		return fmt.Sprintf("缺少必填请求头 %s。", requiredHeader.ParamName)
	}
	var requiredParam *privateapi.RequiredParamError
	if errors.As(err, &requiredParam) {
		return fmt.Sprintf("缺少必填参数 %s。", requiredParam.ParamName)
	}
	var tooMany *privateapi.TooManyValuesForParamError
	if errors.As(err, &tooMany) {
		return fmt.Sprintf("参数 %s 只能有一个值。", tooMany.ParamName)
	}
	return "请求参数格式不正确。"
}
