package problem

// Code is a stable UPPER_SNAKE business error code (00 §5.3).
//
// It is a type alias (not a defined type) on purpose: the rest of the codebase
// already passes plain strings around (W0 skeleton), and the alias keeps both
// forms assignable while giving us one documented vocabulary.
type Code = string

// Error codes from 00 §5.3. Additions require a contract change (oasdiff)
// plus the matching entry in api/openapi/components/errors.yaml.
const (
	InvalidArgument       Code = "INVALID_ARGUMENT"        // 400
	Unauthenticated       Code = "UNAUTHENTICATED"         // 401
	PermissionDenied      Code = "PERMISSION_DENIED"       // 403
	CSRFFailed            Code = "CSRF_FAILED"             // 403
	NotFound              Code = "NOT_FOUND"               // 404
	MethodNotAllowed      Code = "METHOD_NOT_ALLOWED"      // 405  (I-24: W0 skeleton already used it)
	NotAcceptable         Code = "NOT_ACCEPTABLE"          // 406
	AlreadyExists         Code = "ALREADY_EXISTS"          // 409
	FailedPrecondition    Code = "FAILED_PRECONDITION"     // 409
	IdempotencyInProgress Code = "IDEMPOTENCY_IN_PROGRESS" // 409
	Gone                  Code = "GONE"                    // 410
	PayloadTooLarge       Code = "PAYLOAD_TOO_LARGE"       // 413
	UnsupportedMediaType  Code = "UNSUPPORTED_MEDIA_TYPE"  // 415
	Unprocessable         Code = "UNPROCESSABLE"           // 422
	ExportTooLarge        Code = "EXPORT_TOO_LARGE"        // 422
	IdempotencyKeyReused  Code = "IDEMPOTENCY_KEY_REUSED"  // 422
	UpgradeRequired       Code = "UPGRADE_REQUIRED"        // 426
	RateLimited           Code = "RATE_LIMITED"            // 429
	Internal              Code = "INTERNAL"                // 500
	Unavailable           Code = "UNAVAILABLE"             // 503
)

// codeStatus is the default HTTP status for each code. Error mapping is done
// once at the boundary (§I-1): callers set the status explicitly when the code
// alone is ambiguous (e.g. FAILED_PRECONDITION is always 409).
var codeStatus = map[Code]int{
	InvalidArgument:       400,
	Unauthenticated:       401,
	PermissionDenied:      403,
	CSRFFailed:            403,
	NotFound:              404,
	MethodNotAllowed:      405,
	NotAcceptable:         406,
	AlreadyExists:         409,
	FailedPrecondition:    409,
	IdempotencyInProgress: 409,
	Gone:                  410,
	PayloadTooLarge:       413,
	UnsupportedMediaType:  415,
	Unprocessable:         422,
	ExportTooLarge:        422,
	IdempotencyKeyReused:  422,
	UpgradeRequired:       426,
	RateLimited:           429,
	Internal:              500,
	Unavailable:           503,
}

// StatusFor returns the default HTTP status for code, or 500 for unknown codes.
func StatusFor(code Code) int {
	if status, ok := codeStatus[code]; ok {
		return status
	}
	return 500
}
