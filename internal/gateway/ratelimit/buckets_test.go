package ratelimit

import (
	"fmt"
	"testing"
	"time"
)

var twice = Spec{Every: time.Hour, Burst: 2}

// A refused request leaves nothing behind, so someone refused over and over
// under new keys cannot fill the memory.
func TestARefusedRequestLeavesNoEntry(t *testing.T) {
	t.Parallel()
	b := NewBuckets()
	shared := Bucket{Key: "shared", Spec: twice}
	for i := range 100 {
		_, ok := b.Take(shared, Bucket{Key: fmt.Sprint("client-", i), Spec: twice})
		if ok != (i < 2) {
			t.Fatalf("request %d: taken %v", i, ok)
		}
	}
	if n := len(b.entries); n != 3 {
		t.Errorf("%d entries, want the shared bucket's and the two requests' it let through", n)
	}
}

// However many keys are seen, the set holds at most maxEntries.
func TestBucketsAreBounded(t *testing.T) {
	t.Parallel()
	b := NewBuckets()
	for i := range maxEntries + 1000 {
		if _, ok := b.Take(Bucket{Key: fmt.Sprint("client-", i), Spec: twice}); !ok {
			t.Fatalf("client %d refused", i)
		}
	}
	if n := len(b.entries); n > maxEntries {
		t.Errorf("%d entries, want at most %d", n, maxEntries)
	}
}

// Ready says whether Take would be let through, and takes nothing.
func TestReadyTakesNothing(t *testing.T) {
	t.Parallel()
	b := NewBuckets()
	one := Bucket{Key: "client", Spec: twice}
	for range 10 {
		if _, ok := b.Ready(one); !ok {
			t.Fatal("not ready before anything was taken")
		}
	}
	b.Take(one)
	b.Take(one)
	if wait, ok := b.Ready(one); ok || wait <= 0 || wait > time.Hour {
		t.Errorf("an empty bucket: ready %v, wait %v", ok, wait)
	}
}
