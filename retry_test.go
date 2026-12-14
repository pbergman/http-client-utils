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

	if resp.StatusCode != http.StatusOK || calls.Load() != 2 || elapsed < 1*time.Second {
		t.Errorf("unexpected result: status=%d calls=%d elapsed=%v", resp.StatusCode, calls.Load(), elapsed)
	}
}

func TestRetryTransport_CustomBackoffAndStopAtMaxAttempts(t *testing.T) {
	var calls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	cfg := &mockRetryConfig{
		maxAttempts: 3,
		retryCodes:  []int{http.StatusBadGateway},
	}

	rt := NewRetryTransport(http.DefaultTransport, cfg, &testLogger{t: t}, nil)
	rt.SetBackoffDelay(func(attempt uint) time.Duration {
		return 20 * time.Millisecond
	})

	client := &http.Client{Transport: rt}
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("expected 502 Bad Gateway, got %d", resp.StatusCode)
	}
	if calls.Load() != 3 {
		t.Errorf("expected exactly 3 calls, got %d", calls.Load())
	}
}

func TestRetryTransport_Voters(t *testing.T) {
	var calls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("X-No-Retry", "true")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	cfg := &mockRetryConfig{
		maxAttempts: 3,
		retryCodes:  []int{http.StatusServiceUnavailable},
	}

	rt := NewRetryTransport(http.DefaultTransport, cfg, &testLogger{t: t}, nil)
	rt.SetBackoffDelay(func(uint) time.Duration { return 10 * time.Millisecond })

	// Abstain- en Retry-voters laten de poging door, maar VoteDeny stopt de retry direct
	rt.AddVoter(func(resp *http.Response, attempt int) Vote {
		return VoteAbstain
	})
	rt.AddVoter(func(resp *http.Response, attempt int) Vote {
		if resp.Header.Get("X-No-Retry") == "true" {
			return VoteDeny
		}
		return VoteRetry
	})

	client := &http.Client{Transport: rt}
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("expected 503 Service Unavailable, got %d", resp.StatusCode)
	}
	if calls.Load() != 1 {
		t.Errorf("expected voter VoteDeny to stop retries after 1 call, got %d", calls.Load())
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
	rt.SetBackoffDelay(func(uint) time.Duration { return 10 * time.Millisecond })

	client := &http.Client{Transport: rt}
	resp, err := client.Post(server.URL, "application/json", bytes.NewBufferString(payload))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated || calls.Load() != 2 {
		t.Errorf("expected 201 Created after 2 calls, got %d after %d calls", resp.StatusCode, calls.Load())
	}
}

func TestRetryTransport_ContextCancelDuringWait(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	cfg := &mockRetryConfig{
		maxAttempts: 3,
		retryCodes:  []int{http.StatusServiceUnavailable},
	}

	rt := NewRetryTransport(http.DefaultTransport, cfg, &testLogger{t: t}, nil)
	rt.SetBackoffDelay(func(uint) time.Duration { return 10 * time.Second })

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	client := &http.Client{Transport: rt}

	_, err := client.Do(req)
	if err == nil {
		t.Fatal("expected context deadline exceeded error, got nil")
	}
}

type trackingReadCloser struct {
	io.Reader
	closed *atomic.Int32
}

func (r trackingReadCloser) Close() error {
	r.closed.Add(1)
	return nil
}

func TestRetryTransport_BufferPoolAndDrain(t *testing.T) {
	t.Run("SetBufferPool propagates through RetryTransport to inner DebugTransport", func(t *testing.T) {
		var out bytes.Buffer
		debugRT := NewDebugTransport(http.DefaultTransport, &mockDebugConfig{level: OutputVerbose, writer: &out})
		retryRT := NewRetryTransport(debugRT, &mockRetryConfig{
			maxAttempts: 2,
			retryCodes:  []int{http.StatusServiceUnavailable},
		}, nil, nil)

		sharedPool := NewBufferPool()
		SetBufferPool(retryRT, sharedPool)

		rt := retryRT.(*retryTransport)
		dt := debugRT.(*debugTransport)

		if rt.getBufferPool() != sharedPool {
			t.Fatal("expected retryTransport to receive sharedPool")
		}
		if dt.getBufferPool() != sharedPool {
			t.Fatal("expected SetBufferPool to traverse through retryTransport to debugTransport")
		}
	})

	t.Run("drains large error bodies and closes intermediate GetBody readers", func(t *testing.T) {
		var calls atomic.Int32
		largeErrBody := bytes.Repeat([]byte("x"), 16*1024) // 16KB (> 4KB drain limit)

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			if calls.Add(1) < 3 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write(largeErrBody)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))
		defer server.Close()

		cfg := &mockRetryConfig{
			maxAttempts: 3,
			retryCodes:  []int{http.StatusServiceUnavailable},
		}

		rt := NewRetryTransport(http.DefaultTransport, cfg, &testLogger{t: t}, nil)
		rt.SetBackoffDelay(func(uint) time.Duration { return 5 * time.Millisecond })

		var closedCount atomic.Int32
		req, err := http.NewRequest(http.MethodPost, server.URL, trackingReadCloser{
			Reader: bytes.NewReader([]byte("request-payload")),
			closed: &closedCount,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		req.GetBody = func() (io.ReadCloser, error) {
			return trackingReadCloser{
				Reader: bytes.NewReader([]byte("request-payload")),
				closed: &closedCount,
			}, nil
		}

		client := &http.Client{Transport: rt}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		_ = resp.Body.Close()

		if calls.Load() != 3 {
			t.Fatalf("expected 3 attempts, got %d", calls.Load())
		}
		// Attempt 1 uses original.Body (closed via defer), Attempt 2 opens a GetBody reader
		// that must be closed before Attempt 3 opens its own GetBody reader.
		if closedCount.Load() < 2 {
			t.Fatalf("expected intermediate GetBody readers to be closed, got closedCount=%d", closedCount.Load())
		}
	})
}
