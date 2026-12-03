// Package logbus is a small fan-out broadcaster with a bounded history,
// shared by build jobs and deployments for their live log streams.
//
// Invariants:
//   - Only the owner calls Close. Subscribers release their channel with the
//     cancel func returned by Subscribe; they never close it themselves.
//   - Publish and Emit send while holding the lock, with a non-blocking send,
//     so a send can never race a close (no "send on closed channel" panic).
//   - After Close, Publish/Emit are no-ops and Subscribe returns the history
//     plus an already-closed channel.
package logbus

import "sync"

// DefaultSubscriberBuffer is used when Subscribe is called with buf <= 0.
const DefaultSubscriberBuffer = 64

// Bus is a broadcaster of values of type T with a ring of the last capacity
// published values. The zero value is not usable; call New.
type Bus[T any] struct {
	mu       sync.Mutex
	capacity int
	hist     []T
	subs     []chan T
	closed   bool
}

// New returns a Bus keeping the last capacity values. seed pre-fills the
// history (only its last capacity items are kept); it is copied.
func New[T any](capacity int, seed []T) *Bus[T] {
	if capacity <= 0 {
		capacity = 1
	}
	if len(seed) > capacity {
		seed = seed[len(seed)-capacity:]
	}
	h := make([]T, len(seed), max(len(seed), 16))
	copy(h, seed)
	return &Bus[T]{capacity: capacity, hist: h}
}

// Publish appends v to the history and sends it to every subscriber without
// blocking (a slow subscriber loses the value). No-op after Close.
func (b *Bus[T]) Publish(v T) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	if len(b.hist) >= b.capacity {
		// Drop the oldest; copy down so the backing array doesn't grow forever.
		n := copy(b.hist, b.hist[1:])
		b.hist = b.hist[:n]
	}
	b.hist = append(b.hist, v)
	b.sendLocked(v)
}

// Append is Publish that still records v in the history after Close (with
// nothing to send it to). Actions taken on a finished run, such as removing its
// VMs, use it so their outcome stays in the replayable log.
func (b *Bus[T]) Append(v T) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.hist) >= b.capacity {
		n := copy(b.hist, b.hist[1:])
		b.hist = b.hist[:n]
	}
	b.hist = append(b.hist, v)
	if !b.closed {
		b.sendLocked(v)
	}
}

// Emit sends v to every subscriber without storing it in the history.
// Used for transient events (progress, node updates). No-op after Close.
func (b *Bus[T]) Emit(v T) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.sendLocked(v)
}

func (b *Bus[T]) sendLocked(v T) {
	for _, ch := range b.subs {
		select {
		case ch <- v:
		default:
		}
	}
}

// Snapshot returns a copy of the history.
func (b *Bus[T]) Snapshot() []T {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]T, len(b.hist))
	copy(out, b.hist)
	return out
}

// Subscribe returns a copy of the history, a live channel and a cancel func.
// buf <= 0 means DefaultSubscriberBuffer. After Close the channel is already
// closed. cancel is safe to call more than once and after Close.
func (b *Bus[T]) Subscribe(buf int) (hist []T, ch <-chan T, cancel func()) {
	if buf <= 0 {
		buf = DefaultSubscriberBuffer
	}
	c := make(chan T, buf)
	b.mu.Lock()
	defer b.mu.Unlock()
	hist = make([]T, len(b.hist))
	copy(hist, b.hist)
	if b.closed {
		close(c)
		return hist, c, func() {}
	}
	b.subs = append(b.subs, c)
	cancel = func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		for i, x := range b.subs {
			if x == c {
				// Build a new slice: never shift the shared backing array.
				ns := make([]chan T, 0, len(b.subs)-1)
				ns = append(ns, b.subs[:i]...)
				ns = append(ns, b.subs[i+1:]...)
				b.subs = ns
				if !b.closed {
					close(c)
				}
				return
			}
		}
	}
	return hist, c, cancel
}

// Close marks the bus closed and closes every subscriber channel.
// Calling it more than once is safe.
func (b *Bus[T]) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for _, c := range b.subs {
		close(c)
	}
	b.subs = nil
}

// Closed reports whether Close has been called.
func (b *Bus[T]) Closed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}
