package clientutils

import (
	"iter"
	"net/http"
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

func (t *TransportHandler) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := sync.OnceValue(func() *http.Request {
		return req.Clone(req.Context())
	})

	for mod := range t.iterate() {
		req = clone()

		if err := mod(req); err != nil {
			return nil, err
		}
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
	return func(req *http.Request) error {
		if req.Header.Get("Content-Type") == "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if req.Header.Get("Accept") == "" {
			req.Header.Set("Accept", "application/json")
		}
		return nil
	}
}
