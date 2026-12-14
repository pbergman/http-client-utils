package clientutils

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"
)

type Logger interface {
	Log(message string, args ...any)
}

type LoggerFunc func(message string, args ...any)

func (f LoggerFunc) Log(message string, args ...any) {
	f(message, args...)
}

// DelayParser inspects a failed HTTP response to determine a custom retry delay
// (for example, from rate-limit headers such as X-Rate-Limit-Reset or Retry-After).
//
// It returns:
//   - delay: the duration to wait before the next retry attempt.
//   - reason: a short label describing the delay source for logging (e.g., "X-Rate-Limit-Reset").
//   - ok: true if a valid delay was extracted and should be used instead of exponential backoff.
type DelayParser func(resp *http.Response) (delay time.Duration, reason string, ok bool)

type Vote int8

const (
	VoteDeny    Vote = -1
	VoteAbstain Vote = 0
	VoteRetry   Vote = 1
)

// RetryVoter evaluates an attempted HTTP round trip and votes on whether it should be retried.
type RetryVoter func(response *http.Response, attempt int) Vote

type RetryConfig interface {
	// GetMaxAttempts should return the maximum number of attempts,
	// including the initial request, before the client fails.
	GetMaxAttempts() int
	// GetRetryCodes will return HTTP status codes that are able to
	// trigger a retry.
	GetRetryCodes() []int
}

type RetryBackoffDelay func(attempt uint) time.Duration

type RetryTransport interface {
	http.RoundTripper
	AddVoter(voter RetryVoter)
	SetBackoffDelay(delay RetryBackoffDelay)
}

type retryTransport struct {
	transport
	config RetryConfig
	parser DelayParser
	logger Logger
	voters []RetryVoter
	delay  RetryBackoffDelay
}

func NewRetryTransport(inner http.RoundTripper, config RetryConfig, logger Logger, parser DelayParser, voters ...RetryVoter) RetryTransport {

	if inner == nil {
		inner = http.DefaultTransport
	}

	return &retryTransport{
		transport: transport{inner: inner},
		delay:     delay,
		config:    config,
		logger:    logger,
		parser:    parser,
		voters:    voters,
	}
}

func (t *retryTransport) SetBackoffDelay(delay RetryBackoffDelay) {
	t.delay = delay
}

func (t *retryTransport) AddVoter(voter RetryVoter) {
	t.voters = append(t.voters, voter)
}

func (t *retryTransport) log(message string, args ...any) {
	if t.logger != nil {
		t.logger.Log(message, args...)
	}
}

func (t *retryTransport) vote(response *http.Response, attempt int) bool {
	for i, c := 0, len(t.voters); i < c; i++ {

		if t.voters[i] == nil {
			continue
		}

		if VoteDeny == t.voters[i](response, attempt) {
			t.log("skipping retry after HTTP %d: denied by voter", response.StatusCode)
			return false
		}
	}

	return true
}

func (t *retryTransport) send(request *http.Request) (*http.Response, bool, error) {

	response, err := t.inner.RoundTrip(request)

	if err != nil {
		return nil, false, err

	}

	return response, slices.Contains(t.config.GetRetryCodes(), response.StatusCode), nil

}

func (t *retryTransport) RoundTrip(original *http.Request) (*http.Response, error) {

	if original.Body != nil && original.GetBody != nil {
		defer func() { _ = original.Body.Close() }()
	}

	var backoff = t.delay

	if backoff == nil {
		backoff = delay
	}

	var (
		request     = original
		maxAttempts = max(1, t.config.GetMaxAttempts())
		response    *http.Response
	)

	for attempt := 1; attempt <= maxAttempts; attempt++ {

		response, retry, err := t.send(request)

		if err != nil {
			return nil, err
		}

		if false == retry || attempt == maxAttempts || false == t.vote(response, attempt) {
			return response, nil
		}

		if request != original && request.Body != nil {
			_ = request.Body.Close()
		}

		request = original.Clone(original.Context())

		if original.Body != nil {

			if original.GetBody == nil {
				t.log("skipping retry after HTTP %d: request body cannot be rewound", response.StatusCode)
				return response, nil
			}

			body, err := original.GetBody()

			if err != nil {
				return nil, err
			}

			request.Body = body
		}

		var (
			waitDelay time.Duration
			reason    string
		)

		if t.parser != nil {
			if parsed, label, ok := t.parser(response); ok && parsed > 0 {
				waitDelay, reason = parsed, label
			}
		}

		if reason == "" {
			waitDelay, reason = backoff(uint(attempt-1)), "backoff"
		}

		t.log("retrying request after HTTP %d (attempt %d/%d), waiting %s (%s)", response.StatusCode, attempt, maxAttempts, waitDelay, reason)

		t.drainAndClose(response)

		if err := t.wait(request.Context(), waitDelay); err != nil {
			return nil, err
		}

	}

	return response, nil

}

// drainAndClose reads and discards up to 4KB of the remaining response body before
// closing it. In Go's net/http client, a response body must be both fully read
// and closed so the underlying TCP/TLS connection can be returned to the idle pool
// for HTTP keep-alive reuse rather than closed and re-established on the next retry.
// The 4KB limit prevents wasting bandwidth on unexpectedly large error payloads.
func (t *retryTransport) drainAndClose(resp *http.Response) {

	if resp == nil || resp.Body == nil {
		return
	}

	var buf = t.getBufferPool().Get()
	defer buf.Close()

	// Ensure a 4KB scratch slice without exceeding bufferMaxSize (64KB).
	buf.Grow(4096)

	var scratch = buf.AvailableBuffer()[:4096]

	_, copyErr := io.CopyBuffer(io.Discard, io.LimitReader(resp.Body, 4096), scratch)

	closeErr := resp.Body.Close()

	if err := errors.Join(copyErr, closeErr); err != nil {
		t.log("failed to drain response body after HTTP %d: %v", resp.StatusCode, err)
	}
}

func (t *retryTransport) wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}

	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// delay calculates a deterministic exponential backoff duration (1s, 2s, 4s, 8s, 16s),
// capped at 30 seconds. Jitter is intentionally omitted since API client operations are
// typically synchronized with a mutex (running one at a time), making concurrent
// retry bursts unlikely while keeping retry behavior and logs predictable.
func delay(attempt uint) time.Duration {

	if attempt >= 5 {
		return 30 * time.Second
	}

	return time.Second * time.Duration(1<<attempt)
}
