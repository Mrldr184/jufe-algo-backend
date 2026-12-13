package http_test

import (
	"context"

	privateapi "jufe-algo/api/gen/go/private"
	admhttp "jufe-algo/internal/adm/internal/http"
)

// admSurface pins the exact generated signatures for every OPS operation.
// The full StrictServerInterface also contains other domains' methods, which the
// composition root supplies via embedded handlers, so asserting the interface
// itself here would be wrong.
var _ interface {
	GetOperationLogs(context.Context, privateapi.GetOperationLogsRequestObject) (privateapi.GetOperationLogsResponseObject, error)
	GetSystemConfigs(context.Context, privateapi.GetSystemConfigsRequestObject) (privateapi.GetSystemConfigsResponseObject, error)
	GetSystemConfig(context.Context, privateapi.GetSystemConfigRequestObject) (privateapi.GetSystemConfigResponseObject, error)
	PatchSystemConfig(context.Context, privateapi.PatchSystemConfigRequestObject) (privateapi.PatchSystemConfigResponseObject, error)
	GetAdminSystemHealth(context.Context, privateapi.GetAdminSystemHealthRequestObject) (privateapi.GetAdminSystemHealthResponseObject, error)
} = (*admhttp.PrivateHandler)(nil)
