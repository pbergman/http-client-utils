package clientutils

import (
	"bytes"
	"sync"
	"sync/atomic"
)

const bufferMaxSize = 64 << 10 // 64KB

type bufferFlag uint32

const (
	bufferFlagDetached bufferFlag = 1 << iota
	bufferFlagPinned

	// Future flags go here:
	// bufferFlagReadOnly
)

func NewBufferPool() *BufferPool {

	var pool = new(BufferPool)

	pool.pool.New = func() interface{} {
		return &Buffer{
			closer: pool.Put,
		}
	}

	return pool
}

type BufferPool struct {
	pool sync.Pool
}

func (b *BufferPool) Get() *Buffer {
	buffer := b.pool.Get().(*Buffer)
	buffer.setFlag(bufferFlagDetached)

	return buffer
}

// Put resets the buffer and returns it to the pool if its capacity does not
// exceed 64KB. Larger buffers are discarded so the garbage collector can reclaim
// the memory instead of retaining oversized allocations in the pool.
func (b *BufferPool) Put(x *Buffer) {

	if x == nil || x.hasFlag(bufferFlagPinned) || !x.clearFlag(bufferFlagDetached) || x.Cap() > bufferMaxSize {
		return
	}

	x.Reset()
	b.pool.Put(x)
}

type Buffer struct {
	bytes.Buffer
	closer func(x *Buffer)
	flags  atomic.Uint32
}

// Pin prevents the buffer from being reset or returned to the pool when Close
// or Put is called. Use this when retaining the underlying Bytes() slice beyond
// the buffer's lifecycle.
func (b *Buffer) Pin() {
	b.setFlag(bufferFlagPinned)
}

// Unpin allows a previously pinned buffer to be returned to the pool on the next
// Close or Put call.
func (b *Buffer) Unpin() {
	b.clearFlag(bufferFlagPinned)
}

func (b *Buffer) Close() error {

	if nil != b.closer {
		b.closer(b)
	}

	return nil
}

func (b *Buffer) setFlag(flag bufferFlag) bool {
	return b.flags.Or(uint32(flag))&uint32(flag) == 0
}

func (b *Buffer) clearFlag(flag bufferFlag) bool {
	return b.flags.And(^uint32(flag))&uint32(flag) != 0
}

func (b *Buffer) hasFlag(flag bufferFlag) bool {
	return b.flags.Load()&uint32(flag) != 0
}

type BufferPoolAware interface {
	SetBufferPool(pool *BufferPool)
}
