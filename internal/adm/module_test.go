package adm

import "testing"

func TestNewRequiresDatabase(t *testing.T) {
	requirePanic(t, "Deps.Database", func() { New(Deps{}) })
}

// requirePanic asserts that wiring without a required dependency fails fast
// instead of failing on the first request.
func requirePanic(t *testing.T, want string, fn func()) {
	t.Helper()
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatalf("New without %s did not panic", want)
		}
	}()
	fn()
}
