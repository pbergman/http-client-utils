# Client Utils

Zero-dependency HTTP client utilities designed to reduce code duplication and speed up the development of custom `net/http` client implementations in Go.

This package provides composable `http.RoundTripper` middleware for common REST API client tasks without forcing provider-specific authentication or rate-limit assumptions:

- **Request Modifiers (`TransportHandler`)** – Clones an outgoing `*http.Request` once per round trip and applies ordered, thread-safe modifiers (base URI resolution, JSON headers, authentication headers, etc.).
- **User-Agent Generation (`UserAgentModifier`)** – Builds an RFC-compliant `User-Agent` string automatically from Go's `runtime/debug.BuildInfo` (including module version, host binary, and wrapped libraries) or uses a configured override.
- **Retry Transport (`RetryTransport`)** – Handles retries with deterministic exponential backoff (`1s, 2s, 4s, 8s, 16s`, capped at `30s`), request body rewinding (`GetBody`), response draining for HTTP keep-alive reuse, context-aware waiting, and pluggable rate-limit header parsers.
- **Debug Transport & Logger (`DebugTransport`, `NewDebugLogger`)** – Logs single-line request summaries, full HTTP wire dumps (`[c]` / `[s]`), and retry events based on configurable verbosity levels (`OutputVerbose`, `OutputVeryVerbose`, `OutputDebug`).

## Installation

```bash
go get https://github.com/pbergman/http-client-utils
```

```go
import clientutils "github.com/pbergman/http-client-utils"
```

## Usage

### 1. Request Modifiers & User-Agent

`NewTransportHandler` wraps an `http.RoundTripper` and runs `RequestModifier` functions in registration order. If no modifiers are registered, the original request passes straight through with zero allocations.

```go
baseURI, _ := url.Parse("https://example.com")

handler := clientutils.NewTransportHandler(
	http.DefaultTransport,
	clientutils.BaseURIModifier(baseURI),
	clientutils.UserAgentModifier[Client](""), // "" generates a default User-Agent from build info
	clientutils.JSONHeadersModifier(),
    clientutils.HeadersModifier(http.Header{"X-Api-Version": {"2"}}),
	func(req *http.Request) error {
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	},
)

httpClient := &http.Client{Transport: handler}
```

#### Generated User-Agent Example

When `UserAgentModifier[Client]("")` is used inside a host binary, `DefaultUserAgent[Client]()` produces:

```text
owner-client/0.1.0 (host-app/2.8.4; +https://github.com)
```

### 2. Retry Transport

`NewRetryTransport` wraps an `http.RoundTripper` and retries failed requests matching `RetryConfig.GetRetryCodes()` up to `RetryConfig.GetMaxAttempts()` times.

```go
type retryConfig struct{}

func (retryConfig) GetMaxAttempts() int { return 3 }
func (retryConfig) GetRetryCodes() []int {
	return []int{
		http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout,
	}
}

// Optional custom header parser (e.g., X-Rate-Limit-Reset or Retry-After)
rateLimitParser := func(resp *http.Response) (time.Duration, string, bool) {
	if val := resp.Header.Get("X-Rate-Limit-Reset"); val != "" {
		if ts, err := strconv.ParseInt(val, 10, 64); err == nil {
			if wait := time.Until(time.Unix(ts, 0)); wait > 0 {
				return wait.Truncate(time.Second) + time.Second, "X-Rate-Limit-Reset", true
			}
		}
	}
	return 0, "", false
}

retryTransport := clientutils.NewRetryTransport(
	handler,
	retryConfig{},
	clientutils.NewDebugLogger(debugCfg, clientutils.OutputVerbose), // or nil / custom Logger
	rateLimitParser,
)

httpClient := &http.Client{Transport: retryTransport}
```

### 3. Debug Transport & Shared Logging

`NewDebugTransport` wraps an `http.RoundTripper` to output request/response diagnostics when `DebugConfig.DebugOutputLevel()` is `OutputVerbose` or higher. Pairing it with `NewDebugLogger` lets a single `DebugConfig` drive both HTTP wire logs and retry backoff logs:

```go
debugTransport := clientutils.NewDebugTransport(http.DefaultTransport, debugCfg)
retryLogger := clientutils.NewDebugLogger(debugCfg, clientutils.OutputVerbose)
```

### 4. Composing the Full Middleware Stack

```text
http.Client
  └── RetryTransport (retries 429 / 5xx with rate-limit header parser & backoff)
        └── AuthTransport (API-specific token injection & 401 refresh)
              └── TransportHandler (applies BaseURI, User-Agent, JSON headers)
                    └── DebugTransport (logs wire traffic per attempt)
                          └── http.DefaultTransport
```

### 5. Shared Buffer Pool

`DebugTransport` and `RetryTransport` lazily initialize internal `BufferPool` instances on demand to avoid heap allocations during wire logging and response draining. To share a single pool across your entire transport stack, pass your `http.RoundTripper` or `*http.Client` to `SetBufferPool`:

```go
pool := clientutils.NewBufferPool()
client := clientutils.SetBufferPool(&http.Client{
	Transport: retryTransport,
}, pool)
```

`BufferPool` can also be used directly in application code. Buffers up to 64KB are automatically reset and recycled on `Close()`, while larger buffers are left for garbage collection. Call `buf.Pin()` when retaining `buf.Bytes()` beyond `defer buf.Close()`, then `buf.Unpin()` and `buf.Close()` when finished.

## License

MIT