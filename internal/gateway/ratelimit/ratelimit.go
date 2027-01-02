// Package ratelimit holds the gateway's token buckets (sign-in attempts,
// webhook deliveries) and finds the client address they are keyed on.
package ratelimit

import (
	"hash/maphash"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Login attempt limits per address. Every attempt counts, right or wrong,
// which also bounds the password-hashing work one client can cause. Guesses
// at one username from one address hit the tight limit, so a guesser locks
// out only its own address. An IPv6 client is one /64.
var (
	perIPLimit     = Spec{Every: 2 * time.Second, Burst: 20}
	perUserIPLimit = Spec{Every: 12 * time.Second, Burst: 5}
)

// Wrong passwords at one username, from any address: after LoginFailures
// of them every attempt at it is refused, the right password included, until
// loginWindow has passed since the first. A refusal is not a failure, so the
// username opens again when the window ends however often it was tried
// meanwhile, and a right password empties the count. (OWASP ASVS 2.2.1.)
//
// Usernames are counted in loginSlots slots by a keyed hash, so someone
// cycling usernames cannot grow the table past that; two usernames in one
// slot share its count.
const (
	LoginFailures = 10
	loginWindow   = 15 * time.Minute
	loginSlots    = 1 << 16
)

const (
	limiterSweep = time.Minute
	// maxEntries bounds a set's memory. Past it a new key takes the place of
	// any other, whose bucket is then full again: a flood from that many
	// keys costs limits, never memory, and locks nobody out.
	maxEntries = 1 << 16
)

// Spec is a bucket's refill interval and size.
type Spec struct {
	Every time.Duration
	Burst int
}

// Bucket is one limit applied to one key.
type Bucket struct {
	Key  string
	Spec Spec
}

// Buckets is a set of token buckets by key. One that is full again is
// dropped: a key with no bucket gets a full one. A refused request adds none,
// and there are at most maxEntries. Every limiter of the gateway is one of
// these.
type Buckets struct {
	mu        sync.Mutex
	entries   map[string]*rate.Limiter
	lastSweep time.Time
	now       func() time.Time
}

// NewBuckets returns an empty set on the real clock.
func NewBuckets() *Buckets {
	return &Buckets{entries: map[string]*rate.Limiter{}, now: time.Now}
}

// Take takes one token from each bucket. If any is empty it takes nothing
// and returns how long to wait.
func (b *Buckets) Take(wanted ...Bucket) (time.Duration, bool) {
	_, wait, ok := b.TakeBack(wanted...)
	return wait, ok
}

// TakeBack is Take for something that may not happen after all: giveBack
// returns the tokens; only its first call counts.
func (b *Buckets) TakeBack(wanted ...Bucket) (giveBack func(), wait time.Duration, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if now.Sub(b.lastSweep) >= limiterSweep {
		for k, e := range b.entries {
			if e.TokensAt(now) >= float64(e.Burst()) {
				delete(b.entries, k)
			}
		}
		b.lastSweep = now
	}
	rs := make([]*rate.Reservation, len(wanted))
	var added []string
	for i, w := range wanted {
		e, ok := b.entries[w.Key]
		if !ok {
			e = rate.NewLimiter(rate.Every(w.Spec.Every), w.Spec.Burst)
			b.entries[w.Key] = e
			added = append(added, w.Key)
		}
		rs[i] = e.ReserveN(now, 1)
		wait = max(wait, rs[i].DelayFrom(now))
	}
	if wait > 0 {
		for _, r := range rs {
			r.CancelAt(now)
		}
		for _, k := range added {
			delete(b.entries, k)
		}
		return nil, wait, false
	}
	for other := range b.entries {
		if len(b.entries) <= maxEntries {
			break
		}
		delete(b.entries, other)
	}
	return sync.OnceFunc(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, w := range wanted {
			// Not Cancel, which does nothing once a reservation's time has
			// come. Taking -1 adds a token; a bucket never holds more than
			// its burst, and one dropped meanwhile is full.
			if e, ok := b.entries[w.Key]; ok {
				e.ReserveN(b.now(), -1)
			}
		}
	}), 0, true
}

// Login limits sign-in attempts: token buckets per client address and per
// (username, client address), and a count of wrong passwords per username.
type Login struct {
	*Buckets
	seed maphash.Seed

	mu     sync.Mutex
	failed map[uint64]*failures
}

// failures is the recent wrong passwords in one slot of usernames.
type failures struct {
	n     int
	first time.Time
	// checking is the attempts admitted and not settled yet. Each holds a
	// place as if it will fail, so attempts made together cannot overrun
	// the count.
	checking int
}

// NewLogin returns an empty login limiter on the clock now.
func NewLogin(now func() time.Time) *Login {
	b := NewBuckets()
	b.now = now
	return &Login{Buckets: b, seed: maphash.MakeSeed(), failed: map[uint64]*failures{}}
}

// Allow takes one attempt from the per-address buckets.
func (l *Login) Allow(ip, username string) (time.Duration, bool) {
	addr := AddrKey(ip)
	return l.Take(
		Bucket{"ip:" + addr, perIPLimit},
		Bucket{"userip:" + username + "\x00" + addr, perUserIPLimit},
	)
}

// Outcome is how an admitted sign-in attempt ended.
type Outcome int

const (
	// Unchecked: the password was never compared (the request ended, the
	// server was busy), so the attempt counts for nothing.
	Unchecked Outcome = iota
	Wrong
	Right
)

// Attempt admits one sign-in at username, or says how long until one is
// admitted. The caller reports the outcome through settle; only its first
// call counts.
func (l *Login) Attempt(username string) (settle func(Outcome), wait time.Duration, ok bool) {
	slot := maphash.String(l.seed, username) % loginSlots
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	f := l.failed[slot]
	if f == nil {
		f = &failures{}
		l.failed[slot] = f
	}
	if f.n > 0 && now.Sub(f.first) >= loginWindow {
		f.n = 0
	}
	if f.n >= LoginFailures {
		return nil, f.first.Add(loginWindow).Sub(now), false
	}
	if f.n+f.checking >= LoginFailures {
		return nil, time.Second, false
	}
	f.checking++
	settled := false
	return func(o Outcome) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if settled {
			return
		}
		settled = true
		f.checking--
		switch o {
		case Wrong:
			if f.n == 0 {
				f.first = l.now()
			}
			f.n++
		case Right:
			f.n = 0
		}
		if f.n == 0 && f.checking == 0 {
			delete(l.failed, slot)
		}
	}, 0, true
}

// AddrKey is the key of a client address: an IPv6 address by its /64, which
// one client usually holds whole.
func AddrKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is6() || a.Is4In6() {
		return ip
	}
	p, err := a.Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}

// ClientIP is the address limits are keyed on. When the peer is a
// trusted proxy it is the rightmost X-Forwarded-For entry that is not a
// trusted proxy: entries left of it were written by the client and can be
// forged. A malformed entry, which a trusted proxy would not write, falls
// back to the peer.
func ClientIP(r *http.Request, trusted []netip.Prefix) string {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	addr := peer.Addr().Unmap()
	if !isTrusted(addr, trusted) {
		return addr.String()
	}
	var hops []string
	for _, line := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(line, ",")...)
	}
	client := addr
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return addr.String()
		}
		client = hop.Unmap()
		if !isTrusted(client, trusted) {
			break
		}
	}
	return client.String()
}

// TrustedPeer reports whether r came straight from a trusted proxy, whose
// X-Forwarded headers are believed.
func TrustedPeer(r *http.Request, trusted []netip.Prefix) bool {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	return err == nil && isTrusted(peer.Addr().Unmap(), trusted)
}

// SharedPeer reports whether r came straight from a private or loopback
// address while no proxy is trusted: most likely an ingress or load balancer
// that every client comes through, so its address tells no client apart and a
// bucket keyed on it would be one bucket for everybody.
func SharedPeer(r *http.Request, trusted []netip.Prefix) bool {
	if len(trusted) > 0 {
		return false
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	a := peer.Addr().Unmap()
	return a.IsPrivate() || a.IsLoopback()
}

func isTrusted(a netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
