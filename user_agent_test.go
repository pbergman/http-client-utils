package clientutils

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type dummyProvider struct{}

func TestUserAgent_String(t *testing.T) {
	tests := []struct {
		name     string
		ua       UserAgent
		expected string
	}{
		{
			name: "product only",
			ua: UserAgent{
				Product: "libdns-transip",
			},
			expected: "libdns-transip",
		},
		{
			name: "product and version",
			ua: UserAgent{
				Product: "libdns-transip",
				Version: "1.2.3",
			},
			expected: "libdns-transip/1.2.3",
		},
		{
			name: "product, version, and comments",
			ua: UserAgent{
				Product:  "libdns-transip",
				Version:  "1.2.3",
				Comments: []string{"caddy/2.8.0", "+https://github.com"},
			},
			expected: "libdns-transip/1.2.3 (caddy/2.8.0; +https://github.com)",
		},
		{
			name: "product with comments and no version",
			ua: UserAgent{
				Product:  "libdns-transip",
				Comments: []string{"git+abc1234"},
			},
			expected: "libdns-transip (git+abc1234)",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.ua.String(); got != tc.expected {
				t.Errorf("expected %q, got %q", tc.expected, got)
			}
		})
	}
}

func TestUserAgent_AddComment(t *testing.T) {
	ua := UserAgent{
		Product: "libdns-transip",
		Version: "0.1.0",
	}

	ua.AddComment("caddy/2.8.0", -1)
	ua.AddComment("+https://github.com", -1)
	ua.AddComment("pbergman-provider/0.2.0", 1)
	ua.AddComment("first-comment", 0)
	ua.AddComment("last-comment", 99)

	expected := "libdns-transip/0.1.0 (first-comment; caddy/2.8.0; pbergman-provider/0.2.0; +https://github.com; last-comment)"
	if got := ua.String(); got != expected {
		t.Errorf("expected %q, got %q", expected, got)
	}
}

func TestDefaultUserAgent(t *testing.T) {
	ua := DefaultUserAgent[dummyProvider]()

	if !strings.HasPrefix(ua, "pbergman-libdns-client-utils") {
		t.Errorf("expected User-Agent to start with module owner and base name, got %q", ua)
	}

	if !strings.Contains(ua, "+https://github.com") {
		t.Errorf("expected User-Agent to contain package URL comment, got %q", ua)
	}

	builtInUA := DefaultUserAgent[string]()
	if !strings.HasPrefix(builtInUA, "http-client") {
		t.Errorf("expected fallback product name 'http-client' for built-in type, got %q", builtInUA)
	}
}

func TestHelpers(t *testing.T) {
	if got := cleanVersion(""); got != "dev" {
		t.Errorf("expected 'dev' for empty version, got %q", got)
	}
	if got := cleanVersion("(devel)"); got != "dev" {
		t.Errorf("expected 'dev' for (devel), got %q", got)
	}
	if got := cleanVersion("v1.4.2"); got != "1.4.2" {
		t.Errorf("expected '1.4.2', got %q", got)
	}

	if got := moduleBaseName("github.com/libdns/transip"); got != "transip" {
		t.Errorf("expected 'transip', got %q", got)
	}
	if got := moduleBaseName("github.com/libdns/transip/v2"); got != "transip" {
		t.Errorf("expected 'transip' for /v2 module path, got %q", got)
	}
	if got := moduleBaseName("github.com/libdns/transip/v2provider"); got != "v2provider" {
		t.Errorf("expected 'v2provider', got %q", got)
	}
}

func TestUserAgentModifier(t *testing.T) {
	var receivedUA string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedUA = r.Header.Get("User-Agent")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	t.Run("uses generated default when empty string passed", func(t *testing.T) {
		handler := NewTransportHandler(
			http.DefaultTransport,
			UserAgentModifier[dummyProvider](""),
		)
		client := &http.Client{Transport: handler}

		resp, err := client.Get(server.URL)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		resp.Body.Close()

		expected := DefaultUserAgent[dummyProvider]()
		if receivedUA != expected {
			t.Errorf("expected %q, got %q", expected, receivedUA)
		}
	})

	t.Run("uses custom agent when provided", func(t *testing.T) {
		handler := NewTransportHandler(
			http.DefaultTransport,
			UserAgentModifier[dummyProvider]("custom-client/2.0"),
		)
		client := &http.Client{Transport: handler}

		resp, err := client.Get(server.URL)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		resp.Body.Close()

		if receivedUA != "custom-client/2.0" {
			t.Errorf("expected 'custom-client/2.0', got %q", receivedUA)
		}
	})

	t.Run("does not overwrite existing User-Agent header on request", func(t *testing.T) {
		handler := NewTransportHandler(
			http.DefaultTransport,
			UserAgentModifier[dummyProvider]("custom-client/2.0"),
		)
		client := &http.Client{Transport: handler}

		req, _ := http.NewRequest(http.MethodGet, server.URL, nil)
		req.Header.Set("User-Agent", "request-specific-agent/3.0")

		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		resp.Body.Close()

		if receivedUA != "request-specific-agent/3.0" {
			t.Errorf("expected 'request-specific-agent/3.0', got %q", receivedUA)
		}
	})
}
