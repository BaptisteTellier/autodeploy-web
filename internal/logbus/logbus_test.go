package logbus

import (
	"fmt"
	"sync"
	"testing"
)

func TestPublishSnapshotEmit(t *testing.T) {
	b := New[string](3, []string{"a", "b", "c", "d"})
	if got := b.Snapshot(); fmt.Sprint(got) != "[b c d]" {
		t.Fatalf("seed trim: %v", got)
	}
	hist, ch, cancel := b.Subscribe(0)
	defer cancel()
	if len(hist) != 3 {
		t.Fatalf("hist=%v", hist)
	}
	b.Emit("progress")
	b.Publish("e")
	if v := <-ch; v != "progress" {
		t.Fatalf("got %q", v)
	}
	if v := <-ch; v != "e" {
		t.Fatalf("got %q", v)
	}
	if got := b.Snapshot(); fmt.Sprint(got) != "[c d e]" {
		t.Fatalf("emit must not be stored / ring: %v", got)
	}
}

func TestSubscribeAfterClose(t *testing.T) {
	b := New[int](10, nil)
	b.Publish(1)
	b.Close()
	b.Close() // idempotent
	b.Publish(2)
	hist, ch, cancel := b.Subscribe(1)
	cancel()
	if len(hist) != 1 {
		t.Fatalf("hist=%v", hist)
	}
	if _, ok := <-ch; ok {
		t.Fatal("channel should be closed")
	}
}

func TestConcurrentNoPanic(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("panic: %v", r)
		}
	}()
	for round := 0; round < 20; round++ {
		b := New[int](100, nil)
		var wg sync.WaitGroup
		for g := 0; g < 50; g++ {
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				for i := 0; i < 50; i++ {
					switch i % 4 {
					case 0:
						b.Publish(i)
					case 1:
						b.Emit(i)
					default:
						_, ch, cancel := b.Subscribe(2)
						select {
						case <-ch:
						default:
						}
						cancel()
						cancel()
					}
				}
			}(g)
		}
		wg.Add(1)
		go func() { defer wg.Done(); b.Close() }()
		wg.Wait()
	}
}

func TestAppendAfterCloseKeepsHistory(t *testing.T) {
	b := New[int](2, nil)
	b.Publish(1)
	b.Close()
	b.Append(2)
	b.Append(3)
	if got := b.Snapshot(); len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Fatalf("history = %v, want [2 3]", got)
	}
}
