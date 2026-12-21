package repo

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/revlist"
)

// maxPackObjects bounds the objects one push may send.
const maxPackObjects = 4 * MaxFiles

// checkPack reads a pushed pack's object headers, and each delta's target
// size, before anything is kept: a file over MaxFileBytes, a push whose
// files add up to more than MaxTotalBytes or that sends too many objects is
// refused. Each object is inflated only up to the size it declares, which
// is checked first, so a small, well-compressed pack cannot fill memory.
func checkPack(pack []byte) error {
	sc := packfile.NewScanner(bytes.NewReader(pack))
	_, count, err := sc.Header()
	if err != nil {
		return errors.New("the push could not be read")
	}
	if count > maxPackObjects {
		return fmt.Errorf("the push sends more than %d objects", maxPackObjects)
	}
	tooBig := fmt.Errorf("a file is larger than %d MB", MaxFileBytes>>20)
	var total int64
	for range count {
		h, err := sc.NextObjectHeader()
		if err != nil {
			return errors.New("the push could not be read")
		}
		if h.Length > MaxFileBytes {
			return tooBig
		}
		size := h.Length
		var delta bytes.Buffer
		w := io.Discard
		if h.Type == plumbing.OFSDeltaObject || h.Type == plumbing.REFDeltaObject {
			w = &delta
		}
		if _, _, err := sc.NextObject(w); err != nil {
			return errors.New("the push could not be read")
		}
		if w == &delta {
			// A delta begins with its source's size, then its result's.
			rest := delta.Bytes()
			if _, rest, err = leb128(rest); err == nil {
				var target uint64
				if target, _, err = leb128(rest); err == nil {
					if target > MaxFileBytes {
						return tooBig
					}
					size = int64(target)
				}
			}
			if err != nil {
				return errors.New("the push could not be read")
			}
		}
		if total += size; total > MaxTotalBytes {
			return fmt.Errorf("the push adds more than %d MB", MaxTotalBytes>>20)
		}
	}
	return nil
}

// leb128 decodes the little-endian base-128 number at the start of b.
func leb128(b []byte) (uint64, []byte, error) {
	var n uint64
	for i, c := range b {
		if i > 9 {
			break
		}
		n |= uint64(c&0x7f) << (7 * i)
		if c&0x80 == 0 {
			return n, b[i+1:], nil
		}
	}
	return 0, nil, errors.New("bad number")
}

// checkReachable refuses a branch at commit h unless the repository holds
// h and everything it reaches, and every tree it reaches is one a checkout
// can make safely: names that are not empty, ".", "..", ".git" (in any
// case) or hold "/", each once, and no links or submodules.
func (r *Repo) checkReachable(h plumbing.Hash) error {
	if _, err := object.GetCommit(r.st, h); err != nil {
		return errors.New("it names a commit the push did not send: push the whole history")
	}
	if _, err := revlist.Objects(r.st, []plumbing.Hash{h}, nil); err != nil {
		return errors.New("it reaches something the push did not send: push the whole history")
	}
	seen := map[plumbing.Hash]bool{}
	iter, err := object.GetCommit(r.st, h)
	if err != nil {
		return err
	}
	return object.NewCommitPreorderIter(iter, nil, nil).ForEach(func(c *object.Commit) error {
		return r.checkTree(c.TreeHash, seen)
	})
}

func (r *Repo) checkTree(h plumbing.Hash, seen map[plumbing.Hash]bool) error {
	if seen[h] {
		return nil
	}
	seen[h] = true
	t, err := object.GetTree(r.st, h)
	if err != nil {
		return errors.New("it reaches something the push did not send: push the whole history")
	}
	names := map[string]bool{}
	for _, e := range t.Entries {
		low := strings.ToLower(e.Name)
		switch {
		case e.Name == "" || e.Name == "." || e.Name == ".." || low == ".git" || strings.ContainsAny(e.Name, "/\x00"):
			return fmt.Errorf("it holds a file Tapas does not keep: %q", e.Name)
		case names[e.Name]:
			return fmt.Errorf("it holds %q twice in one folder", e.Name)
		}
		names[e.Name] = true
		switch e.Mode {
		case filemode.Regular, filemode.Executable, filemode.Deprecated:
		case filemode.Dir:
			if err := r.checkTree(e.Hash, seen); err != nil {
				return err
			}
		default:
			return fmt.Errorf("it holds %q, a link or a submodule, which Tapas does not keep", e.Name)
		}
	}
	return nil
}

// reachable is every object a branch reaches.
func (r *Repo) reachable() (map[plumbing.Hash]bool, error) {
	var heads []plumbing.Hash
	for _, h := range r.Branches() {
		heads = append(heads, plumbing.NewHash(h))
	}
	out := map[plumbing.Hash]bool{}
	if len(heads) == 0 {
		return out, nil
	}
	objs, err := revlist.Objects(r.st, heads, nil)
	if err != nil {
		return nil, err
	}
	for _, h := range objs {
		out[h] = true
	}
	return out, nil
}

// Unreachable are the objects the repository held when loaded that no
// branch reaches any more (a removed draft's alone): the store may drop
// them.
func (r *Repo) Unreachable() []string {
	reach, err := r.reachable()
	if err != nil {
		return nil
	}
	var out []string
	for h := range r.loaded {
		if !reach[h] {
			out = append(out, h.String())
		}
	}
	return out
}
