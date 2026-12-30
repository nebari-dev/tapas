// Package leftover ends what a locked command left running: a process it
// started with nohup or setsid, or by forking twice, is no child of anyone
// who could end it.
//
// javo-sandbox marks itself (Mark), and so everything it ever starts, by two
// hard resource limits that a process inherits and can lower but not raise.
// One is the mark and the other goes down as the mark goes up, so a process
// can neither take its mark off nor take another's: any other pair is no
// mark of an answer under way, and Kill ends it.
package leftover

// Max is the highest mark; the lowest is 1.
const Max = 700_000

// pair is what the second limit and the mark add up to. The second limit is
// that on POSIX message queues, 819200 bytes on every Linux unless someone
// set it, of which a marked process keeps at least 100000. The mark is the
// limit on file locks, which Linux has not used since 2.4.
const pair = 800_000

// limits are a process's two hard limits, as Kill reads them.
type limits struct{ locks, queues uint64 }

// ended reports whether a process with the limits l is to be ended: it has a
// mark, for the platform's own have the limits own, and it is none of live.
func (l limits) ended(own limits, live []int) bool {
	if l.locks >= own.locks {
		return false
	}
	for _, m := range live {
		if l == (limits{uint64(m), pair - uint64(m)}) {
			return false
		}
	}
	return true
}
