package app

// Cross-domain read port used by IAM (invite codes live in ops.system_configs,
// read through the ADM Reader rather than touching the ops schema directly).

import "jufe-algo/internal/platform/configreader"

// ConfigReader is the ops.system_configs read port (implemented by internal/adm).
type ConfigReader = configreader.Reader

// ErrConfigNotFound re-exports configreader.ErrNotFound so callers can branch
// without importing the platform package (narrow seam for tests).
var ErrConfigNotFound = configreader.ErrNotFound
