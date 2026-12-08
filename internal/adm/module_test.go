package adm

import "testing"

func TestNewRequiresDatabase(t *testing.T) {
	requirePanic(t, "Deps.Database", func() { New(Deps{}) })
}

func TestNewRequiresSessions(t *testing.T) {
	requirePanic(t, "Deps.Sessions", func() {
		New(Deps{Database: nil})
	})
}

// requirePanic asserts that wiring without a required dependency fails fast
// instead of degrading to an anonymous/forged actor at request time.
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
