package clientutils

import (
	"iter"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"sync"
)

type RequestModifier func(*http.Request) error

type TransportHandler struct {
	inner     http.RoundTripper
	modifiers []RequestModifier
	locker    sync.RWMutex
}

func NewTransportHandler(inner http.RoundTripper, modifiers ...RequestModifier) *TransportHandler {
	if inner == nil {
		inner = http.DefaultTransport
	}

	handler := &TransportHandler{
		inner:     inner,
		modifiers: make([]RequestModifier, 0, len(modifiers)),
	}

	for i, c := 0, len(modifiers); i < c; i++ {
		if modifiers[i] != nil {
			handler.AddModifier(modifiers[i], i)
		}
	}

	return handler
}

func (t *TransportHandler) Unwrap() http.RoundTripper {
	return t.inner
}

func (t *TransportHandler) AddModifier(modifier RequestModifier, idx int) {
	if modifier == nil {
		return
	}

	t.locker.Lock()
	defer t.locker.Unlock()

	if idx < 0 || idx >= len(t.modifiers) {
		t.modifiers = append(t.modifiers, modifier)
	} else {
		t.modifiers = slices.Insert(t.modifiers, idx, modifier)
	}
}

func (t *TransportHandler) iterate() iter.Seq[RequestModifier] {
	return func(yield func(RequestModifier) bool) {
		t.locker.RLock()
		defer t.locker.RUnlock()

		for i, c := 0, len(t.modifiers); i < c; i++ {
			if !yield(t.modifiers[i]) {
				return
			}
		}
	}
}

func (t *TransportHandler) update(req *http.Request) (*http.Request, error) {
	t.locker.RLock()
	defer t.locker.RUnlock()

	if len(t.modifiers) == 0 {
		return req, nil
	}

	req = req.Clone(req.Context())

	for _, mod := range t.modifiers {
		if err := mod(req); err != nil {
			return nil, err
		}
	}

	return req, nil
}

func (t *TransportHandler) RoundTrip(req *http.Request) (*http.Response, error) {

	req, err := t.update(req)

	if err != nil {
		return nil, err
	}

	return t.inner.RoundTrip(req)
}

func BaseURIModifier(base *url.URL) RequestModifier {
	return func(req *http.Request) error {
		if base != nil {
			req.URL = base.ResolveReference(req.URL)
		}
		return nil
	}
}

func JSONHeadersModifier() RequestModifier {
	return HeadersModifier(map[string][]string{
		"Content-Type": {"application/json"},
		"Accept":       {"application/json"},
	})
}

func HeadersModifier(values map[string][]string) RequestModifier {

	if len(values) == 0 {
		return nil
	}

	var headers = make(map[string][]string, len(values))

	for k, v := range values {
		headers[textproto.CanonicalMIMEHeaderKey(k)] = slices.Clone(v)
	}

	return func(req *http.Request) error {
		for k, v := range values {
			if 0 == len(req.Header[k]) {
				req.Header[k] = v
			}
		}
		return nil
	}
}
