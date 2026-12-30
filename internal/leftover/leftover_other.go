//go:build !linux

package leftover

import "context"

// Kill has nothing to end: no command is locked in here.
func Kill(context.Context, []int) error { return nil }
