package user

import "testing"

func TestNormalizeBootstrapAdminInput(t *testing.T) {
	tests := []struct {
		name         string
		username     string
		password     string
		wantUsername string
		wantPassword string
		wantOK       bool
	}{
		{name: "both empty", wantOK: false},
		{name: "username only", username: "admin", wantOK: false},
		{name: "password only", password: "pass", wantOK: false},
		{name: "trimmed", username: " admin ", password: " secret-password ", wantUsername: "admin", wantPassword: "secret-password", wantOK: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			username, password, ok := normalizeBootstrapAdminInput(tt.username, tt.password)
			if ok != tt.wantOK || username != tt.wantUsername || password != tt.wantPassword {
				t.Fatalf("normalizeBootstrapAdminInput() = (%q, %q, %v), want (%q, %q, %v)",
					username, password, ok, tt.wantUsername, tt.wantPassword, tt.wantOK)
			}
		})
	}
}
