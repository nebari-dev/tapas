package netprobe

import (
	"context"
	"fmt"
	"time"
)

// Held waits until the network policy of the pod it runs in is in force: the
// URL control, which the policy allows, answers, and the address refused
// ("host:port"), which it does not, takes no connection, twice in a row with
// interval between. A cluster can apply a policy a while after a pod starts
// (the Amazon VPC CNI's standard mode), and until then the pod reaches
// everything. An error says that it was not seen within deadline. A refused
// connection counts as none: some clusters answer so for what a policy
// forbids, so refused must be an address where something always listens.
func Held(ctx context.Context, control, refused string, timeout, interval, deadline time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	for seen := 0; ; {
		open := connect(ctx, refused, timeout) == Connected
		if ctx.Err() == nil && !open && reaches(ctx, control, timeout) {
			seen++
		} else {
			seen = 0
		}
		if seen == 2 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the network policy of this pod was not in force within %s: %s must answer and %s must not (it did: %t)", deadline, control, refused, open)
		case <-time.After(interval):
		}
	}
}
