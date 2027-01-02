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

// A bucket that takes long to refill is not forgotten before it is full
// again, however long nobody asks; once full it is dropped.
func TestABucketIsKeptUntilItIsFullAgain(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	b := NewBuckets()
	b.now = func() time.Time { return now }
	slow := Bucket{"slow", Spec{Every: 10 * time.Minute, Burst: 3}}
	other := Bucket{"other", Spec{Every: time.Second, Burst: 1}}
	for range 3 {
		if _, ok := b.Take(slow); !ok {
			t.Fatal("refused within the burst")
		}
	}
	now = now.Add(20 * time.Minute)
	b.Take(other) // drops what is full
	for i := range 3 {
		if _, ok := b.Take(slow); ok != (i < 2) {
			t.Fatalf("after 20 minutes, take %d: %v", i, ok)
		}
	}
	now = now.Add(30 * time.Minute)
	b.Take(other)
	if _, ok := b.entries["slow"]; ok || len(b.entries) != 1 {
		t.Fatalf("a full bucket is kept: %v", b.entries)
	}
}

// Giving a take back returns its tokens to every bucket, once.
func TestATakeCanBeGivenBack(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	b := NewBuckets()
	b.now = func() time.Time { return now }
	app, person := Bucket{"app", Spec{Every: time.Hour, Burst: 1}}, Bucket{"person", Spec{Every: time.Hour, Burst: 2}}
	giveBack, _, ok := b.TakeBack(app, person)
	if !ok {
		t.Fatal("refused")
	}
	now = now.Add(time.Second)
	if _, _, ok := b.TakeBack(app, person); ok {
		t.Fatal("admitted past the burst")
	}
	giveBack()
	giveBack()
	if _, ok := b.Take(app, person); !ok {
		t.Fatal("refused after the take was given back")
	}
	if _, ok := b.Take(person); !ok {
		t.Fatal("the other bucket did not get its token back")
	}
	if _, ok := b.Take(person); ok {
		t.Fatal("given back twice")
	}

	// A full bucket gets no more than its burst.
	giveBack, _, _ = b.TakeBack(Bucket{"full", Spec{Every: time.Minute, Burst: 1}})
	now = now.Add(time.Hour)
	giveBack()
	b.Take(Bucket{"full", Spec{Every: time.Minute, Burst: 1}})
	if _, ok := b.Take(Bucket{"full", Spec{Every: time.Minute, Burst: 1}}); ok {
		t.Fatal("a bucket held more than its burst")
	}
}
