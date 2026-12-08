package http

// Contract projection for export.export_jobs (never exposes file_path/error_message).

import (
	openapi_types "github.com/oapi-codegen/runtime/types"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/export/app"
)

// toExportJob maps the app view onto the generated ExportJob.
func toExportJob(view app.View) privateapi.ExportJob {
	job := view.Job
	var targetID *openapi_types.UUID
	if job.TargetID != nil {
		id := openapi_types.UUID(*job.TargetID)
		targetID = &id
	}
	var errorCode *string
	if job.ErrorCode != "" {
		code := job.ErrorCode
		errorCode = &code
	}
	return privateapi.ExportJob{
		Id:            openapi_types.UUID(job.ID),
		TargetType:    privateapi.ExportTargetType(job.TargetType),
		TargetId:      targetID,
		Format:        privateapi.ExportFormat(job.Format),
		PackageFormat: privateapi.ExportPackageFormat(job.PackageFormat),
		Status:        privateapi.ExportJobStatus(job.Status),
		Rows:          job.Rows,
		Students:      job.Students,
		Bytes:         job.Bytes,
		ErrorCode:     errorCode,
		CreatedAt:     job.CreatedAt,
		FinishedAt:    job.FinishedAt,
		ExpiresAt:     job.ExpiresAt,
		Downloadable:  view.Downloadable,
	}
}
