package http

// Generated request/response aliases keep the handler signatures readable while
// remaining exactly the generated types (aliases are identical types, so the
// strict-server interface is still satisfied).

import privateapi "jufe-algo/api/gen/go/private"

type (
	requestGetExportJobs  = privateapi.GetExportJobsRequestObject
	responseGetExportJobs = privateapi.GetExportJobsResponseObject
	requestPostExportJob  = privateapi.PostExportJobRequestObject
	responsePostExportJob = privateapi.PostExportJobResponseObject
	requestGetExportJob   = privateapi.GetExportJobRequestObject
	responseGetExportJob  = privateapi.GetExportJobResponseObject
	requestGetExportFile  = privateapi.GetExportJobFileRequestObject
	responseGetExportFile = privateapi.GetExportJobFileResponseObject
)
