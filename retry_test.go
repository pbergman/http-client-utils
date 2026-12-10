package clientutils

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

type testLogger struct {
	t *testing.T
}

func (l *testLogger) Log(message string, args ...any) {
	l.t.Helper()
	l.t.Logf(message, args...)
}

type mockRetryConfig struct {
	maxAttempts int
	retryCodes  []int
}

func (m *mockRetryConfig) GetMaxAttempts() int  { return m.maxAttempts }
func (m *mockRetryConfig) GetRetryCodes() []int { return m.retryCodes }

func TestRetryTransport_SuccessWithoutRetry(t *testing.T) {
	var calls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg := &mockRetryConfig{
		maxAttempts: 3,
		retryCodes:  []int{http.StatusTooManyRequests, http.StatusServiceUnavailable},
	}

	rt := NewRetryTransport(http.DefaultTransport, cfg, &testLogger{t: t}, nil)
	client := &http.Client{Transport: rt}

	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}
	if calls.Load() != 1 {
		t.Errorf("expected 1 call, got %d", calls.Load())
	}
}

func TestRetryTransport_CustomDelayParser(t *testing.T) {
	var calls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			resetAt := time.Now().Add(1 * time.Second).Unix()
			w.Header().Set("X-Rate-Limit-Reset", strconv.FormatInt(resetAt, 10))
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg := &mockRetryConfig{
		maxAttempts: 3,
		retryCodes:  []int{http.StatusTooManyRequests},
	}

	parser := func(resp *http.Response) (time.Duration, string, bool) {
		if val := resp.Header.Get("X-Rate-Limit-Reset"); val != "" {
			if ts, err := strconv.ParseInt(val, 10, 64); err == nil {
				if d := time.Until(time.Unix(ts, 0)); d > 0 {
					return d.Truncate(time.Second) + time.Second, "X-Rate-Limit-Reset", true
				}
			}
		}
		return 0, "", false
	}

	rt := NewRetryTransport(http.DefaultTransport, cfg, &testLogger{t: t}, parser)
	client := &http.Client{Transport: rt}

	start := time.Now()
	resp, err := client.Get(server.URL)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}
	if calls.Load() != 2 {
		t.Errorf("expected 2 calls, got %d", calls.Load())
	}
	if elapsed < 1*time.Second {
		t.Errorf("expected at least 1s wait from X-Rate-Limit-Reset, waited %v", elapsed)
	}
}

func TestRetryTransport_FallbackToBackoffAndStopAtMaxAttempts(t *testing.T) {
	var calls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	cfg := &mockRetryConfig{
		maxAttempts: 2,
		retryCodes:  []int{http.StatusBadGateway},
	}

	parser := func(resp *http.Response) (time.Duration, string, bool) {
		return 0, "", false
	}

	rt := NewRetryTransport(http.DefaultTransport, cfg, &testLogger{t: t}, parser)
	client := &http.Client{Transport: rt}

	start := time.Now()
	resp, err := client.Get(server.URL)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("expected 502 Bad Gateway, got %d", resp.StatusCode)
	}
	if calls.Load() != 2 {
		t.Errorf("expected exactly 2 calls, got %d", calls.Load())
	}
	if elapsed < 1*time.Second {
		t.Errorf("expected 1s backoff on first retry, waited %v", elapsed)
	}
}

func TestRetryTransport_PostBodyRewind(t *testing.T) {
	var calls atomic.Int32
	payload := `{"dnsEntry":{"name":"www","type":"A","content":"1.2.3.4"}}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if string(body) != payload {
			t.Errorf("expected payload %q on call %d, got %q", payload, calls.Load()+1, string(body))
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()

	cfg := &mockRetryConfig{
		maxAttempts: 2,
		retryCodes:  []int{http.StatusServiceUnavailable},
	}

	rt := NewRetryTransport(http.DefaultTransport, cfg, &testLogger{t: t}, nil)
	client := &http.Client{Transport: rt}

	resp, err := client.Post(server.URL, "application/json", bytes.NewBufferString(payload))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Errorf("expected 201 Created, got %d", resp.StatusCode)
	}
	if calls.Load() != 2 {
		t.Errorf("expected 2 calls, got %d", calls.Load())
	}
}

func TestRetryTransport_ContextCancelDuringWait(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resetAt := time.Now().Add(30 * time.Second).Unix()
		w.Header().Set("X-Rate-Limit-Reset", strconv.FormatInt(resetAt, 10))
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()

	cfg := &mockRetryConfig{
		maxAttempts: 3,
		retryCodes:  []int{http.StatusTooManyRequests},
	}

	parser := func(resp *http.Response) (time.Duration, string, bool) {
		if val := resp.Header.Get("X-Rate-Limit-Reset"); val != "" {
			if ts, err := strconv.ParseInt(val, 10, 64); err == nil {
				if d := time.Until(time.Unix(ts, 0)); d > 0 {
					return d, "X-Rate-Limit-Reset", true
				}
			}
		}
		return 0, "", false
	}

	rt := NewRetryTransport(http.DefaultTransport, cfg, &testLogger{t: t}, parser)
	client := &http.Client{Transport: rt}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	_, err := client.Do(req)
	if err == nil {
		t.Fatal("expected context deadline exceeded error, got nil")
	}
}
