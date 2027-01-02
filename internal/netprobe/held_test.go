package netprobe

import (
	"context"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A pod's policies can come into force a while after it starts: what waits
// for them goes on only once what they refuse is refused, and not before.
func TestHeldWaitsForAPolicyThatComesLate(t *testing.T) {
	t.Parallel()
	up := httptest.NewServer(Listener())
	defer up.Close()
	open, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	const late = 300 * time.Millisecond
	time.AfterFunc(late, func() { open.Close() })
	start := time.Now()
	if err := Held(context.Background(), up.URL, open.Addr().String(), time.Second, 20*time.Millisecond, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < late {
		t.Errorf("held after %s, while the policy came after %s", took, late)
	}
}

// Without a policy nothing goes on, nor when it cannot be told: nothing
// answers at all.
func TestHeldFailsWithoutAProof(t *testing.T) {
	t.Parallel()
	up, down := httptest.NewServer(Listener()), httptest.NewServer(Listener())
	defer up.Close()
	down.Close()
	addr := func(s *httptest.Server) string { return strings.TrimPrefix(s.URL, "http://") }
	for name, tc := range map[string][2]string{
		"both answer":    {up.URL, addr(up)},
		"neither does":   {down.URL, addr(down)},
		"only the wrong": {down.URL, addr(up)},
	} {
		if err := Held(context.Background(), tc[0], tc[1], time.Second, 10*time.Millisecond, 200*time.Millisecond); err == nil {
			t.Errorf("%s: held", name)
		}
	}
}
