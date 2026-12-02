package spider

import (
	"net/http/cookiejar"
	"testing"
	"time"
)

func TestNewHTTPClientUsesUnifiedTimeout(t *testing.T) {
	client := NewHTTPClient(nil)
	if client.Timeout != 30*time.Second {
		t.Fatalf("client.Timeout = %v, want 30s", client.Timeout)
	}
	if client.Jar != nil {
		t.Fatalf("client.Jar = %v, want nil", client.Jar)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New returned error: %v", err)
	}
	withJar := NewHTTPClient(jar)
	if withJar.Jar != jar {
		t.Fatalf("NewHTTPClient did not keep the supplied cookie jar")
	}
}
