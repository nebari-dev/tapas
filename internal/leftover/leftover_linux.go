package leftover

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Mark marks this process and everything it starts from now on.
func Mark(n int) error {
	if n < 1 || n > Max {
		return fmt.Errorf("%d is no mark (1 to %d)", n, Max)
	}
	for resource, limit := range map[int]uint64{unix.RLIMIT_LOCKS: uint64(n), unix.RLIMIT_MSGQUEUE: pair - uint64(n)} {
		if err := unix.Setrlimit(resource, &unix.Rlimit{Cur: limit, Max: limit}); err != nil {
			return fmt.Errorf("marking the command: %w", err)
		}
	}
	return nil
}

// clean is how many looks in a row must find nothing, and between is the
// time between two.
const (
	clean   = 3
	between = 5 * time.Millisecond
)

// Kill ends every marked process but those of the marks live. It returns nil
// once none is left, and an error when that could not be told before ctx
// ended.
func Kill(ctx context.Context, live []int) error {
	own, err := limitsOf("self")
	if err != nil {
		return err
	}
	for found := 0; found < clean; found++ {
		none, err := look(own, live)
		if err != nil {
			return err
		}
		if !none {
			found = -1
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("ending what a command left running: %w", ctx.Err())
		case <-time.After(between):
		}
	}
	return nil
}

// look ends the marked processes it finds and reports whether there were
// none. One that was gone before it was looked at may have started another
// as it went, so it counts as one: the kernel lists processes by number, and
// a new one gets a higher number, so no chain of them gets by unseen.
func look(own limits, live []int) (bool, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	none := true
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		l, err := limitsOf(e.Name())
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ESRCH) {
			none = false
			continue
		}
		if err != nil {
			return false, err
		}
		if !l.ended(own, live) || dead(e.Name()) {
			continue
		}
		none = false
		if err := unix.Kill(pid, unix.SIGKILL); err != nil && !errors.Is(err, unix.ESRCH) {
			return false, fmt.Errorf("ending process %d: %w", pid, err)
		}
	}
	return none, nil
}

// limitsOf reads the hard limits of the process pid, which every process may.
func limitsOf(pid string) (limits, error) {
	b, err := os.ReadFile("/proc/" + pid + "/limits")
	if err != nil {
		return limits{}, err
	}
	var l limits
	read := 0
	for line := range strings.Lines(string(b)) {
		for name, to := range map[string]*uint64{"Max file locks": &l.locks, "Max msgqueue size": &l.queues} {
			rest, ok := strings.CutPrefix(line, name)
			if !ok {
				continue
			}
			f := strings.Fields(rest) // soft, hard, unit
			if len(f) < 2 {
				continue
			}
			if f[1] == "unlimited" {
				*to = math.MaxUint64
			} else if *to, err = strconv.ParseUint(f[1], 10, 64); err != nil {
				return limits{}, err
			}
			read++
		}
	}
	if read != 2 {
		// A process that is just gone has an empty file.
		if len(b) == 0 {
			return limits{}, fs.ErrNotExist
		}
		return limits{}, errors.New("a process's limits could not be read")
	}
	return l, nil
}

// dead is whether the process pid ended, with every thread, and only waits
// to be collected.
func dead(pid string) bool {
	b, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return false
	}
	// The state follows the name, in parentheses, which may hold any.
	i := bytes.LastIndexByte(b, ')')
	if i < 0 || i+2 >= len(b) || b[i+2] != 'Z' && b[i+2] != 'X' {
		return false
	}
	threads, err := os.ReadDir("/proc/" + pid + "/task")
	return err == nil && len(threads) <= 1
}
