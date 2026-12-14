package clientutils

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

func TestTransportHandler_OrderAndSingleClone(t *testing.T) {
	var order []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v6/domains" {
			t.Errorf("expected path /v6/domains, got %s", r.URL.Path)
		}
		if r.Header.Get("X-Order") != "1,2,3" {
			t.Errorf("expected X-Order 1,2,3, got %s", r.Header.Get("X-Order"))
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	baseURI, _ := url.Parse(server.URL)

	mod1 := func(r *http.Request) error {
		order = append(order, "first")
		r.Header.Set("X-Order", "1")
		return nil
	}
	mod3 := func(r *http.Request) error {
		order = append(order, "third")
		r.Header.Set("X-Order", r.Header.Get("X-Order")+",3")
		return nil
	}
	mod2 := func(r *http.Request) error {
		order = append(order, "second")
		r.Header.Set("X-Order", r.Header.Get("X-Order")+",2")
		return nil
	}

	handler := NewTransportHandler(
		http.DefaultTransport,
		BaseURIModifier(baseURI),
		nil,
		mod1,
		mod3,
	)
	handler.AddModifier(mod2, 2)
	handler.AddModifier(nil, -1)

	originalReq, _ := http.NewRequest(http.MethodGet, "/v6/domains", nil)
	client := &http.Client{Transport: handler}

	resp, err := client.Do(originalReq)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if originalReq.Header.Get("X-Order") != "" {
		t.Error("expected original request not to be mutated")
	}
	if !slices.Equal(order, []string{"first", "second", "third"}) {
		t.Errorf("unexpected execution order: %v", order)
	}
}

func TestTransportHandler_ModifierErrorAbortsRequest(t *testing.T) {
	expectedErr := errors.New("modifier failure")
	var secondCalled atomic.Bool

	handler := NewTransportHandler(
		http.DefaultTransport,
		func(r *http.Request) error {
			return expectedErr
		},
		func(r *http.Request) error {
			secondCalled.Store(true)
			return nil
		},
	)

	req, _ := http.NewRequest(http.MethodGet, "http://example.invalid", nil)
	_, err := handler.RoundTrip(req)
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected error %v, got %v", expectedErr, err)
	}
	if secondCalled.Load() {
		t.Error("expected subsequent modifiers not to run after an error")
	}
}

func TestBaseURIModifier(t *testing.T) {
	base, _ := url.Parse("https://transip.nl")

	t.Run("resolves relative URL against base", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "domains/example.nl", nil)
		if err := BaseURIModifier(base)(req); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.URL.String() != "https://transip.nl/domains/example.nl" {
			t.Errorf("unexpected resolved URL: %s", req.URL.String())
		}
	})

	t.Run("ignores nil base URI", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
		if err := BaseURIModifier(nil)(req); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.URL.String() != "https://example.com" {
			t.Errorf("expected URL to remain unchanged, got %s", req.URL.String())
		}
	})
}

func TestJSONHeadersModifier(t *testing.T) {
	t.Run("sets default JSON headers when missing", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, "https://example.com", nil)
		if err := JSONHeadersModifier()(req); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := req.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("expected Content-Type application/json, got %q", got)
		}
		if got := req.Header.Get("Accept"); got != "application/json" {
			t.Errorf("expected Accept application/json, got %q", got)
		}
	})

	t.Run("preserves existing headers", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, "https://example.com", nil)
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("Accept", "application/xml")

		if err := JSONHeadersModifier()(req); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := req.Header.Get("Content-Type"); got != "text/plain" {
			t.Errorf("expected existing Content-Type text/plain, got %q", got)
		}
		if got := req.Header.Get("Accept"); got != "application/xml" {
			t.Errorf("expected existing Accept application/xml, got %q", got)
		}
	})
}

func TestTransportHandler_ConcurrentAccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	handler := NewTransportHandler(http.DefaultTransport)
	client := &http.Client{Transport: handler}

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)

		go func() {
			defer wg.Done()
			handler.AddModifier(func(r *http.Request) error {
				r.Header.Set("X-Test", "1")
				return nil
			}, -1)
		}()

		go func() {
			defer wg.Done()
			resp, err := client.Get(server.URL)
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
	}

	wg.Wait()
}

func TestMapHeadersModifier(t *testing.T) {
	t.Run("returns nil when map is empty", func(t *testing.T) {
		if mod := HeadersModifier(nil); mod != nil {
			t.Error("expected nil modifier for nil map")
		}
		if mod := HeadersModifier(map[string][]string{}); mod != nil {
			t.Error("expected nil modifier for empty map")
		}
	})

	t.Run("canonicalizes keys and supports multi-value headers", func(t *testing.T) {
		input := map[string][]string{
			"x-custom-header": {"val1", "val2"},
		}
		mod := HeadersModifier(input)

		// Mutate caller's map after creating modifier to ensure isolation.
		input["x-custom-header"][0] = "mutated"
		input["x-injected"] = []string{"bad"}

		req, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
		if err := mod(req); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if got := req.Header.Values("X-Custom-Header"); !slices.Equal(got, []string{"val1", "val2"}) {
			t.Errorf("expected [val1 val2], got %v", got)
		}
		if req.Header.Get("X-Injected") != "" {
			t.Error("expected post-construction map mutation not to affect modifier")
		}

		// Mutate request header slice and verify a subsequent request is unaffected.
		req.Header.Add("X-Custom-Header", "val3")

		req2, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
		if err := mod(req2); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := req2.Header.Values("X-Custom-Header"); !slices.Equal(got, []string{"val1", "val2"}) {
			t.Errorf("expected subsequent request to still receive [val1 val2], got %v", got)
		}
	})
}

func TestTransportHandler_UnwrapAndSetBufferPool(t *testing.T) {
	var out bytes.Buffer
	debugRT := NewDebugTransport(http.DefaultTransport, &mockDebugConfig{level: OutputVerbose, writer: &out})
	handler := NewTransportHandler(debugRT, JSONHeadersModifier())

	if handler.Unwrap() != debugRT {
		t.Fatal("expected TransportHandler.Unwrap() to return inner debugRT")
	}

	sharedPool := NewBufferPool()
	SetBufferPool(handler, sharedPool)

	dt := debugRT.(*debugTransport)
	if dt.getBufferPool() != sharedPool {
		t.Fatal("expected SetBufferPool to pass through TransportHandler to inner debugTransport")
	}
}
