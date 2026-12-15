// Package configreader defines the read port for ops.system_configs.
//
// Teacher invite codes, feature switches and similar operator-managed values
// live in ops.system_configs (jsonb value keyed by text). Only the ADM domain
// writes them; other domains read through this interface so the composition
// root controls the dependency (《数据长什么样》, 《代码怎么组织》).
package configreader

import (
	"context"
	"encoding/json"
	"errors"
)

// ErrNotFound is returned when the key is absent. Callers must treat it as a
// configuration error (fail closed), not as "use an empty default".
var ErrNotFound = errors.New("system config key not found")

// Reader reads one ops.system_configs value.
//
// Implementations must be safe for concurrent use. The returned bytes are the
// raw jsonb value; callers unmarshal into their own type.
type Reader interface {
	Get(ctx context.Context, key string) (json.RawMessage, error)
}
