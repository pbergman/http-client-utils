package clientutils

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

type mockWrapperTransport struct {
	transport
}

func (m *mockWrapperTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return m.inner.RoundTrip(req)
}

func TestDebugTransport_SetBufferPoolAndUnwrap(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	t.Run("SetBufferPool injects shared pool through wrapped transports and http.Client", func(t *testing.T) {
		var out bytes.Buffer
		cfg := &mockDebugConfig{level: OutputDebug, writer: &out}

		debugRT := NewDebugTransport(http.DefaultTransport, cfg)
		wrappedRT := &mockWrapperTransport{transport: transport{inner: debugRT}}
		client := &http.Client{Transport: wrappedRT}

		sharedPool := NewBufferPool()
		returned := SetBufferPool(client, sharedPool)
		if returned != client {
			t.Fatal("expected SetBufferPool to return target unchanged")
		}

		dt, ok := debugRT.(*debugTransport)
		if !ok {
			t.Fatal("expected *debugTransport")
		}
		if dt.getBufferPool() != sharedPool {
			t.Fatal("expected SetBufferPool to propagate sharedPool through wrapper to debugTransport")
		}

		resp, err := client.Get(server.URL)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		_ = resp.Body.Close()
	})

	t.Run("lazy initialization creates pool only when needed", func(t *testing.T) {
		var out bytes.Buffer
		cfg := &mockDebugConfig{level: OutputNone, writer: &out}

		dt := NewDebugTransport(http.DefaultTransport, cfg).(*debugTransport)
		if dt.pool.Load() != nil {
			t.Fatal("expected pool to be nil before first request")
		}

		// OutputNone skips logging, so pool should still remain nil.
		client := &http.Client{Transport: dt}
		resp, err := client.Get(server.URL)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		_ = resp.Body.Close()

		if dt.pool.Load() != nil {
			t.Fatal("expected pool to remain nil when OutputNone skips logging")
		}

		// Switching to OutputVerbose triggers lazy initialization on first log.
		cfg.level = OutputVerbose
		resp, err = client.Get(server.URL)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		_ = resp.Body.Close()

		if dt.pool.Load() == nil {
			t.Fatal("expected pool to be lazily initialized after logging occurred")
		}
	})

	t.Run("SetBufferPool handles nil pool and nil client transport safely", func(t *testing.T) {
		dt := NewDebugTransport(http.DefaultTransport, &mockDebugConfig{})
		SetBufferPool(dt, nil)
		SetBufferPool(&http.Client{}, NewBufferPool())
	})
}
