package repo

import (
	"errors"
	"sort"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

var (
	// ErrNothingToPublish is a draft with nothing the live version lacks.
	ErrNothingToPublish = errors.New("repo: the draft has nothing new")
)

// ConflictError is a draft that changed files the live version also changed
// since the draft began, differently: publishing it would overwrite one of
// the two, so it is refused.
type ConflictError struct{ Paths []string }

func (e *ConflictError) Error() string {
	return "repo: the draft and the live version both changed " + strings.Join(e.Paths, ", ")
}

// merged is the files of the live version with the draft's changes since
// the two parted, file by file: a file only one side changed takes that
// side, a file both changed the same way takes it, and a file both changed
// differently is a conflict.
func (r *Repo) merged(draft string) (map[string]entry, []string, *object.Commit, *object.Commit, error) {
	live, err := r.commitOf(Live)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	d, err := r.commitOf(draft)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if live.Hash == d.Hash {
		return nil, nil, nil, nil, ErrNothingToPublish
	}
	if contains, err := d.IsAncestor(live); err != nil {
		return nil, nil, nil, nil, err
	} else if contains {
		return nil, nil, nil, nil, ErrNothingToPublish
	}
	baseFiles := map[string]entry{}
	if bases, err := live.MergeBase(d); err != nil {
		return nil, nil, nil, nil, err
	} else if len(bases) > 0 {
		if baseFiles, err = r.files(bases[0].Hash); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	liveFiles, err := r.files(live.Hash)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	draftFiles, err := r.files(d.Hash)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	paths := map[string]bool{}
	for _, m := range []map[string]entry{baseFiles, liveFiles, draftFiles} {
		for p := range m {
			paths[p] = true
		}
	}
	out := map[string]entry{}
	var conflicts []string
	for p := range paths {
		b, inBase := baseFiles[p]
		l, inLive := liveFiles[p]
		dr, inDraft := draftFiles[p]
		same := func(x entry, hasX bool, y entry, hasY bool) bool { return hasX == hasY && (!hasX || x == y) }
		var take entry
		var has bool
		switch {
		case same(l, inLive, dr, inDraft):
			take, has = l, inLive
		case same(l, inLive, b, inBase):
			take, has = dr, inDraft
		case same(dr, inDraft, b, inBase):
			take, has = l, inLive
		default:
			conflicts = append(conflicts, p)
			continue
		}
		if has {
			out[p] = take
		}
	}
	// A file on one side and a folder of that name on the other cannot both
	// be: neither is dropped.
	for p := range out {
		for q := range out {
			if strings.HasPrefix(q, p+"/") {
				conflicts = append(conflicts, p)
				break
			}
		}
	}
	sort.Strings(conflicts)
	return out, conflicts, live, d, nil
}

// Changed are the files the draft adds, changes or removes since it parted
// from the live version, by path, with how: "added", "changed" or
// "removed".
func (r *Repo) Changed(draft string) (map[string]string, error) {
	live, err := r.commitOf(Live)
	if err != nil {
		return nil, err
	}
	d, err := r.commitOf(draft)
	if err != nil {
		return nil, err
	}
	base := map[string]entry{}
	if bases, err := live.MergeBase(d); err != nil {
		return nil, err
	} else if len(bases) > 0 {
		if base, err = r.files(bases[0].Hash); err != nil {
			return nil, err
		}
	}
	mine, err := r.files(d.Hash)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for p, e := range mine {
		switch b, ok := base[p]; {
		case !ok:
			out[p] = "added"
		case b != e:
			out[p] = "changed"
		}
	}
	for p := range base {
		if _, ok := mine[p]; !ok {
			out[p] = "removed"
		}
	}
	return out, nil
}

// Conflicts are the files the draft and the live version both changed
// differently since the draft began; none means it can be published.
func (r *Repo) Conflicts(draft string) ([]string, error) {
	_, conflicts, _, _, err := r.merged(draft)
	if errors.Is(err, ErrNothingToPublish) {
		return nil, nil
	}
	return conflicts, err
}

// Publish puts the draft's changes on the live version, as by, in a new
// version whose parents are the live version and the draft. A draft with a
// conflict is refused (*ConflictError) and nothing changes.
func (r *Repo) Publish(draft string, by Signature, message string) (string, error) {
	files, conflicts, live, d, err := r.merged(draft)
	if err != nil {
		return "", err
	}
	if len(conflicts) > 0 {
		return "", &ConflictError{Paths: conflicts}
	}
	tree, err := r.writeTree(blobsOf(files))
	if err != nil {
		return "", err
	}
	return r.commit(Live, tree, []plumbing.Hash{live.Hash, d.Hash}, by, message)
}

// Restore makes the live version's files what they were in version, as by,
// in a new version on top of the live one: nothing of the history goes.
func (r *Repo) Restore(version string, by Signature, message string) (string, error) {
	live, err := r.commitOf(Live)
	if err != nil {
		return "", err
	}
	c, err := object.GetCommit(r.st, plumbing.NewHash(version))
	if err != nil {
		return "", ErrNoVersion
	}
	return r.commit(Live, c.TreeHash, []plumbing.Hash{live.Hash}, by, message)
}
