package clientutils

import (
	"bytes"
	"sync"
	"testing"
)

var payload = bytes.Repeat([]byte("a"), 1024) // 1KB sample write

func BenchmarkBufferPool(b *testing.B) {
	b.Run("BufferPool/Close", func(b *testing.B) {
		pool := NewBufferPool()
		b.ReportAllocs()
		b.ResetTimer()

		for b.Loop() {
			buf := pool.Get()
			buf.Write(payload)
			_ = buf.Close()
		}
	})

	b.Run("BufferPool/Put", func(b *testing.B) {
		pool := NewBufferPool()
		b.ReportAllocs()
		b.ResetTimer()

		for b.Loop() {
			buf := pool.Get()
			buf.Write(payload)
			pool.Put(buf)
		}
	})

	b.Run("RawSyncPool", func(b *testing.B) {
		pool := sync.Pool{
			New: func() any { return new(bytes.Buffer) },
		}
		b.ReportAllocs()
		b.ResetTimer()

		for b.Loop() {
			buf := pool.Get().(*bytes.Buffer)
			buf.Write(payload)
			buf.Reset()
			pool.Put(buf)
		}
	})

	b.Run("UnpooledNewBuffer", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()

		for b.Loop() {
			var buf bytes.Buffer
			buf.Write(payload)
		}
	})
}

func BenchmarkBufferPool_Parallel(b *testing.B) {
	pool := NewBufferPool()
	b.ReportAllocs()
	b.ResetTimer()

	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			buf := pool.Get()
			buf.Write(payload)
			_ = buf.Close()
		}
	})
}
