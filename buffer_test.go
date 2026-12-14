package clientutils

import (
	"bytes"
	"sync"
	"testing"
)

func TestBufferPool_GetPutAndClose(t *testing.T) {
	pool := NewBufferPool()

	buf := pool.Get()
	if buf == nil {
		t.Fatal("expected non-nil buffer from Get")
	}
	if !buf.hasFlag(bufferFlagDetached) {
		t.Fatal("expected bufferFlagDetached to be set after Get")
	}

	buf.WriteString("hello world")
	if err := buf.Close(); err != nil {
		t.Fatalf("unexpected error from Close: %v", err)
	}

	if buf.hasFlag(bufferFlagDetached) {
		t.Fatal("expected bufferFlagDetached to be cleared after Close")
	}
	if buf.Len() != 0 {
		t.Fatalf("expected buffer to be reset on Close, got len %d", buf.Len())
	}

	reused := pool.Get()
	if reused == buf && reused.Len() != 0 {
		t.Fatalf("expected reused buffer to have len 0, got %d", reused.Len())
	}
	_ = reused.Close()
}

func TestBufferPool_DoubleCloseProtection(t *testing.T) {
	pool := NewBufferPool()

	buf := pool.Get()
	buf.WriteString("initial")

	// Close twice in a row before any subsequent Get().
	if err := buf.Close(); err != nil {
		t.Fatalf("first Close failed: %v", err)
	}
	if err := buf.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	pool.Put(buf)

	// Two consecutive Get() calls must never return the same pointer twice.
	first := pool.Get()
	second := pool.Get()

	if first == second {
		t.Fatal("double Close/Put caused the same buffer to be pooled twice")
	}

	_ = first.Close()
	_ = second.Close()
}

func TestBufferPool_CapacityLimit(t *testing.T) {
	t.Run("exact max size is pooled", func(t *testing.T) {
		pool := NewBufferPool()
		buf := pool.Get()
		buf.Grow(bufferMaxSize)

		if buf.Cap() != bufferMaxSize {
			t.Fatalf("expected cap %d, got %d", bufferMaxSize, buf.Cap())
		}

		_ = buf.Close()

		next := pool.Get()
		if next != buf {
			t.Log("note: buffer was not reused (may occur if GC ran)")
		}
		_ = next.Close()
	})

	t.Run("oversized buffer is discarded", func(t *testing.T) {
		pool := NewBufferPool()
		buf := pool.Get()
		buf.Grow(bufferMaxSize + 1)

		if buf.Cap() <= bufferMaxSize {
			t.Fatalf("expected cap > %d, got %d", bufferMaxSize, buf.Cap())
		}

		_ = buf.Close()

		next := pool.Get()
		if next == buf {
			t.Fatal("expected oversized buffer to be discarded, but same pointer was returned")
		}
		_ = next.Close()
	})
}

func TestBufferPool_PinAndUnpin(t *testing.T) {
	pool := NewBufferPool()

	buf := pool.Get()
	buf.WriteString("retained payload")
	buf.Pin()

	// Closing while pinned is a no-op; buffer remains detached and intact.
	if err := buf.Close(); err != nil {
		t.Fatalf("Close while pinned failed: %v", err)
	}
	if !bytes.Equal(buf.Bytes(), []byte("retained payload")) {
		t.Fatalf("pinned buffer was reset on Close: got %q", buf.Bytes())
	}
	if !buf.hasFlag(bufferFlagDetached) {
		t.Fatal("expected bufferFlagDetached to remain set while pinned")
	}

	// Unpinning and closing returns the buffer to the pool.
	buf.Unpin()
	if err := buf.Close(); err != nil {
		t.Fatalf("Close after Unpin failed: %v", err)
	}
	if buf.hasFlag(bufferFlagDetached) {
		t.Fatal("expected bufferFlagDetached to be cleared after Unpin + Close")
	}
	if buf.Len() != 0 {
		t.Fatalf("expected buffer to be reset after Unpin + Close, got len %d", buf.Len())
	}
}

func TestBufferPool_NilSafety(t *testing.T) {
	pool := NewBufferPool()
	pool.Put(nil)

	standalone := &Buffer{}
	if err := standalone.Close(); err != nil {
		t.Fatalf("standalone Close failed: %v", err)
	}
}

func TestBufferPool_ConcurrentAccess(t *testing.T) {
	pool := NewBufferPool()

	const goroutines = 64
	const iterations = 500

	var wg sync.WaitGroup
	wg.Add(goroutines)

	for g := range goroutines {
		go func(id int) {
			defer wg.Done()
			for i := range iterations {
				buf := pool.Get()
				buf.WriteString("concurrent payload test")

				if (id+i)%10 == 0 {
					buf.Pin()
					_ = buf.Close() // ignored while pinned
					buf.Unpin()
				}

				// Deliberately double-close to verify race safety under -race.
				_ = buf.Close()
				_ = buf.Close()
			}
		}(g)
	}

	wg.Wait()
}
