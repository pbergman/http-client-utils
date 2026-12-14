package clientutils

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"os"
	"strconv"
	"time"
)

type OutputLevel uint8

type debugTransport struct {
	transport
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
		transport: transport{inner: inner},
		config:    config,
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
	OutputVerbose     OutputLevel = 0x01
	OutputVeryVerbose OutputLevel = 0x02
	OutputDebug       OutputLevel = 0x03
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
		dumpWire(t.getBufferPool(), req, httputil.DumpRequest, "c", out, level == OutputDebug)
	}

	response, err := t.inner.RoundTrip(req)

	if out != nil && nil != response {

		if level >= OutputVeryVerbose {
			dumpWire(t.getBufferPool(), response, httputil.DumpResponse, "s", out, level == OutputDebug)
		} else {
			dumpLine(t.getBufferPool(), response, out, now)
		}
	}

	return response, err
}

func dumpLine(pool *BufferPool, response *http.Response, write io.Writer, start time.Time) {
	var (
		req = response.Request
		uri string
		buf = pool.Get()
	)
	defer buf.Close()
	if uri = req.RequestURI; "" == uri {
		uri = req.URL.RequestURI()
	}
	var num [24]byte
	buf.WriteByte('[')
	buf.Write(strconv.AppendInt(num[:0], start.UnixMilli(), 10))
	buf.WriteString("] ")
	buf.WriteString(req.Method)
	buf.WriteString(` "`)
	buf.WriteString(uri)
	buf.WriteString(" HTTP/")
	buf.Write(strconv.AppendInt(num[:0], int64(req.ProtoMajor), 10))
	buf.WriteByte('.')
	buf.Write(strconv.AppendInt(num[:0], int64(req.ProtoMinor), 10))
	buf.WriteString(`" `)
	buf.Write(strconv.AppendInt(num[:0], int64(response.StatusCode), 10))
	buf.WriteString(" (")
	buf.WriteString(time.Since(start).Round(time.Millisecond).String())
	buf.WriteString(")\r\n")
	_, _ = write.Write(buf.Bytes())
}

func dumpWire[T *http.Request | *http.Response](pool *BufferPool, x T, d func(T, bool) ([]byte, error), p string, o io.Writer, z bool) {

	if out, err := d(x, z); err == nil {
		out = bytes.TrimRight(out, "\r\n")
		var buf = pool.Get()
		defer buf.Close()
		for len(out) > 0 {
			line, rest, found := bytes.Cut(out, []byte("\n"))
			line = bytes.TrimRight(line, "\r")
			buf.WriteByte('[')
			buf.WriteString(p)
			buf.WriteString("] ")
			buf.Write(line)
			buf.WriteByte('\n')
			if !found {
				break
			}
			out = rest
		}
		_, _ = o.Write(buf.Bytes())
	}
}
