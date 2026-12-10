package clientutils

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"os"
	"time"
)

type OutputLevel uint8

type debugTransport struct {
	inner  http.RoundTripper
	config DebugConfig
}

// NewDebugLogger returns a Logger that writes formatted log lines to config.DebugOutput()
// whenever config.DebugOutputLevel() is at least the given minimum level.
//
// If config is nil or level is OutputNone, it returns nil.
func NewDebugLogger(config DebugConfig, level OutputLevel) Logger {

	if config == nil || level == OutputNone {
		return nil
	}

	return LoggerFunc(func(message string, args ...any) {

		if config.DebugOutputLevel() >= level {

			out := config.DebugOutput()

			if out == nil {
				out = os.Stdout
			}
			_, _ = fmt.Fprintf(out, "[%d] "+message+"\r\n", append([]any{time.Now().UnixMilli()}, args...)...)
		}
	})
}

// NewDebugTransport wraps inner in an http.RoundTripper that logs outgoing
// requests and incoming responses for debugging purposes based on config.
//
// If inner is nil, http.DefaultTransport is used. If config is nil, inner is
// returned unchanged.
func NewDebugTransport(inner http.RoundTripper, config DebugConfig) http.RoundTripper {

	if inner == nil {
		inner = http.DefaultTransport
	}

	if config == nil {
		return inner
	}

	return &debugTransport{
		inner:  inner,
		config: config,
	}
}

type DebugConfig interface {
	DebugOutputLevel() OutputLevel
	DebugOutput() io.Writer
}

// DebugAware is an interface implemented by types that support
// configurable debug logging of client communication.
//
// Implementations typically allow controlling the debug output level
// and destination writer used for HTTP or API requests.
//
// Example:
//
//	type Provider struct {
//		DebugLevel  OutputLevel
//		DebugOutput io.Writer
//		client      *http.Client
//	}
//
//	func (p *Provider) DebugOutputLevel() OutputLevel {
//		return p.DebugLevel
//	}
//
//	func (p *Provider) DebugOutput() io.Writer {
//		return p.DebugOutput
//	}
//
//	func (p *Provider) SetDebug(level OutputLevel, writer io.Writer) {
//		p.DebugLevel = level
//		p.DebugOutput = writer
//	}
//
//	func (p *Provider) getClient() *http.Client {
//		if p.client == nil {
//			p.client = &http.Client{
//				Transport: clientutils.NewDebugTransport(http.DefaultTransport, p),
//			}
//		}
//		return p.client
//	}
type DebugAware interface {
	SetDebug(level OutputLevel, writer io.Writer)
}

const (
	OutputNone        OutputLevel = 0x00
	OutputVerbose                 = 0x01
	OutputVeryVerbose             = 0x02
	OutputDebug                   = 0x03
)

func (t *debugTransport) RoundTrip(req *http.Request) (*http.Response, error) {

	var (
		now   time.Time
		out   io.Writer
		level = t.config.DebugOutputLevel()
	)

	if level >= OutputVerbose {
		out = t.config.DebugOutput()

		if nil == out {
			out = os.Stdout
		}
	}
	if level == OutputVerbose {
		now = time.Now()
	}

	if nil != out && level >= OutputVeryVerbose {
		dumpWire(req, httputil.DumpRequest, "c", out, level == OutputDebug)
	}

	response, err := t.inner.RoundTrip(req)

	if out != nil && nil != response {

		if level >= OutputVeryVerbose {
			dumpWire(response, httputil.DumpResponse, "s", out, level == OutputDebug)
		} else {
			dumpLine(response, out, now)
		}
	}

	return response, err
}

func dumpLine(response *http.Response, write io.Writer, start time.Time) {
	var req = response.Request
	var uri string

	if uri = req.RequestURI; "" == uri {
		uri = req.URL.RequestURI()
	}

	_, _ = fmt.Fprintf(
		write,
		"[%d] %s \"%s HTTP/%d.%d\" %d (%s)\r\n",
		start.UnixMilli(),
		req.Method,
		uri,
		req.ProtoMajor,
		req.ProtoMinor,
		response.StatusCode,
		time.Now().Sub(start).Round(time.Millisecond),
	)
}

func dumpWire[T *http.Request | *http.Response](x T, d func(T, bool) ([]byte, error), p string, o io.Writer, z bool) {
	if out, err := d(x, z); err == nil {
		for _, line := range bytes.Split(bytes.TrimRight(out, "\r\n"), []byte("\n")) {
			_, _ = fmt.Fprintf(o, "[%s] %s\n", p, bytes.TrimRight(line, "\r"))
		}
	}
}
