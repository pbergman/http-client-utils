package clientutils

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type mockDebugConfig struct {
	level  OutputLevel
	writer io.Writer
}

func (m *mockDebugConfig) DebugOutputLevel() OutputLevel { return m.level }
func (m *mockDebugConfig) DebugOutput() io.Writer        { return m.writer }

func TestNewDebugTransport_NilConfigReturnsInner(t *testing.T) {
	rt := NewDebugTransport(http.DefaultTransport, nil)
	if rt != http.DefaultTransport {
		t.Errorf("expected inner transport to be returned directly when config is nil")
	}
}

func TestDebugTransport_Levels(t *testing.T) {
	reqPayload := `{"action":"create","record":"www"}`
	respPayload := `{"status":"created","id":42}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("X-Custom-Resp", "ok")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(respPayload))
	}))
	defer server.Close()

	t.Run("OutputNone produces no output", func(t *testing.T) {
		var buf bytes.Buffer
		cfg := &mockDebugConfig{level: OutputNone, writer: &buf}

		client := &http.Client{Transport: NewDebugTransport(http.DefaultTransport, cfg)}
		resp, err := client.Post(server.URL+"/v6/dns", "application/json", strings.NewReader(reqPayload))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		defer resp.Body.Close()

		if buf.Len() != 0 {
			t.Errorf("expected empty output for OutputNone, got %q", buf.String())
		}
	})

	t.Run("OutputVerbose logs single summary line", func(t *testing.T) {
		var buf bytes.Buffer
		cfg := &mockDebugConfig{level: OutputVerbose, writer: &buf}

		client := &http.Client{Transport: NewDebugTransport(http.DefaultTransport, cfg)}
		resp, err := client.Post(server.URL+"/v6/dns", "application/json", strings.NewReader(reqPayload))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		defer resp.Body.Close()

		out := buf.String()
		if !strings.Contains(out, `POST "/v6/dns HTTP/1.1" 201`) {
			t.Errorf("expected summary line with method, path, and status, got %q", out)
		}
		if strings.Contains(out, reqPayload) || strings.Contains(out, respPayload) {
			t.Errorf("expected no body in OutputVerbose, got %q", out)
		}
	})

	t.Run("OutputVeryVerbose logs headers without bodies", func(t *testing.T) {
		var buf bytes.Buffer
		cfg := &mockDebugConfig{level: OutputVeryVerbose, writer: &buf}

		client := &http.Client{Transport: NewDebugTransport(http.DefaultTransport, cfg)}
		req, _ := http.NewRequest(http.MethodPost, server.URL+"/v6/dns", strings.NewReader(reqPayload))
		req.Header.Set("Authorization", "Bearer test-token")

		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		defer resp.Body.Close()

		out := buf.String()
		if !strings.Contains(out, "[c] POST /v6/dns HTTP/1.1") {
			t.Errorf("expected client request line, got %q", out)
		}
		if !strings.Contains(out, "[c] Authorization: Bearer test-token") {
			t.Errorf("expected Authorization header in wire dump, got %q", out)
		}
		if !strings.Contains(out, "[s] X-Custom-Resp: ok") {
			t.Errorf("expected response header in wire dump, got %q", out)
		}
		if strings.Contains(out, reqPayload) || strings.Contains(out, respPayload) {
			t.Errorf("expected bodies to be omitted in OutputVeryVerbose, got %q", out)
		}
	})

	t.Run("OutputDebug logs headers and full bodies", func(t *testing.T) {
		var buf bytes.Buffer
		cfg := &mockDebugConfig{level: OutputDebug, writer: &buf}

		client := &http.Client{Transport: NewDebugTransport(http.DefaultTransport, cfg)}
		resp, err := client.Post(server.URL+"/v6/dns", "application/json", strings.NewReader(reqPayload))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		defer resp.Body.Close()

		bodyBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("failed reading response body: %v", err)
		}
		if string(bodyBytes) != respPayload {
			t.Errorf("expected caller to still read full response body %q, got %q", respPayload, string(bodyBytes))
		}

		out := buf.String()
		if !strings.Contains(out, "[c] "+reqPayload) {
			t.Errorf("expected request payload in debug dump, got %q", out)
		}
		if !strings.Contains(out, "[s] "+respPayload) {
			t.Errorf("expected response payload in debug dump, got %q", out)
		}
	})
}

func TestDebugTransport_LargeSingleLinePayload(t *testing.T) {
	largeJSON := `{"records":"` + strings.Repeat("a", 100*1024) + `"}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(largeJSON))
	}))
	defer server.Close()

	var buf bytes.Buffer
	cfg := &mockDebugConfig{level: OutputDebug, writer: &buf}

	client := &http.Client{Transport: NewDebugTransport(http.DefaultTransport, cfg)}
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if !strings.Contains(buf.String(), largeJSON) {
		t.Error("expected >64KB single-line JSON payload to be dumped completely without truncation")
	}
}

func TestNewDebugLogger(t *testing.T) {
	t.Run("returns nil when config is nil or level is OutputNone", func(t *testing.T) {
		if logger := NewDebugLogger(nil, OutputVerbose); logger != nil {
			t.Error("expected nil logger when config is nil")
		}

		cfg := &mockDebugConfig{level: OutputDebug, writer: io.Discard}
		if logger := NewDebugLogger(cfg, OutputNone); logger != nil {
			t.Error("expected nil logger when threshold level is OutputNone")
		}
	})

	t.Run("suppresses logs below threshold level", func(t *testing.T) {
		var buf bytes.Buffer
		cfg := &mockDebugConfig{level: OutputVerbose, writer: &buf}

		logger := NewDebugLogger(cfg, OutputVeryVerbose)
		logger.Log("retrying attempt %d/%d", 1, 3)

		if buf.Len() != 0 {
			t.Errorf("expected no log output when config level is below threshold, got %q", buf.String())
		}
	})

	t.Run("writes formatted timestamped line when level meets threshold", func(t *testing.T) {
		var buf bytes.Buffer
		cfg := &mockDebugConfig{level: OutputVerbose, writer: &buf}

		logger := NewDebugLogger(cfg, OutputVerbose)
		logger.Log("retrying request after HTTP %d (attempt %d/%d)", 429, 1, 3)

		out := buf.String()
		if !strings.HasPrefix(out, "[") || !strings.HasSuffix(out, "\r\n") {
			t.Errorf("expected timestamp prefix and CRLF suffix, got %q", out)
		}
		if !strings.Contains(out, "] retrying request after HTTP 429 (attempt 1/3)\r\n") {
			t.Errorf("unexpected log output: %q", out)
		}
	})
}
