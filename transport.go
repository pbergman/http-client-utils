package clientutils

import (
	"net/http"
	"sync/atomic"
)

// RoundTripperUnwrapper is implemented by middleware RoundTrippers that wrap
// an inner http.RoundTripper.
type RoundTripperUnwrapper interface {
	Unwrap() http.RoundTripper
}

// transport provides common middleware plumbing (inner RoundTripper unwrapping
// and lazy BufferPool management) for embedding in concrete transports.
type transport struct {
	pool  atomic.Pointer[BufferPool]
	inner http.RoundTripper
}

// Unwrap returns the underlying http.RoundTripper.
func (b *transport) Unwrap() http.RoundTripper {
	return b.inner
}

// SetBufferPool configures a custom BufferPool if pool is non-nil.
func (b *transport) SetBufferPool(pool *BufferPool) {
	if pool != nil {
		b.pool.Store(pool)
	}
}

// getBufferPool returns the configured BufferPool, lazily initializing a new
// one on first use if none was provided.
func (b *transport) getBufferPool() *BufferPool {
	if p := b.pool.Load(); p != nil {
		return p
	}

	pool := NewBufferPool()

	if b.pool.CompareAndSwap(nil, pool) {
		return pool
	}

	return b.pool.Load()
}

// SetBufferPool attaches pool to target and any wrapped inner RoundTrippers
// that implement BufferPoolAware, returning target unchanged for chaining.
func SetBufferPool[T any](target T, pool *BufferPool) T {
	if pool == nil {
		return target
	}

	var current any = target

	if client, ok := current.(*http.Client); ok && client != nil {
		if client.Transport == nil {
			return target
		}
		current = client.Transport
	}

	for current != nil {
		if aware, ok := current.(BufferPoolAware); ok {
			aware.SetBufferPool(pool)
		}

		unwrapper, ok := current.(RoundTripperUnwrapper)

		if !ok {
			break
		}

		current = unwrapper.Unwrap()
	}

	return target
}
