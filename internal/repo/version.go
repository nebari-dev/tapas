package repo

import (
	"fmt"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// ErrNoVersion is a commit the repository does not have.
var ErrNoVersion = fmt.Errorf("repo: no such version")

// entry is one file of a tree: its blob and its mode.
type entry struct {
	hash plumbing.Hash
	mode filemode.FileMode
}

// files are the files of commit h, by path.
func (r *Repo) files(h plumbing.Hash) (map[string]entry, error) {
	c, err := object.GetCommit(r.st, h)
	if err != nil {
		return nil, ErrNoVersion
	}
	tree, err := c.Tree()
	if err != nil {
		return nil, err
	}
	out := map[string]entry{}
	err = tree.Files().ForEach(func(f *object.File) error {
		out[f.Name] = entry{hash: f.Hash, mode: f.Mode}
		return nil
	})
	return out, err
}

func (r *Repo) commitOf(branch string) (*object.Commit, error) {
	head, err := r.Head(branch)
	if err != nil {
		return nil, err
	}
	return object.GetCommit(r.st, plumbing.NewHash(head))
}

// WriteVersion makes a new version on branch from the latest one of from,
// with changes (a path to its new content; nil content removes the file),
// as by.
func (r *Repo) WriteVersion(branch, from string, changes map[string][]byte, by Signature, message string) (string, error) {
	base, err := r.commitOf(from)
	if err != nil {
		return "", err
	}
	files, err := r.files(base.Hash)
	if err != nil {
		return "", err
	}
	tree := blobsOf(files)
	for p, data := range changes {
		if data == nil {
			delete(tree, p)
			continue
		}
		if len(data) > MaxFileBytes {
			return "", fmt.Errorf("%w: %s", ErrTooLarge, p)
		}
		tree[p] = file{data: data, mode: filemode.Regular}
	}
	h, err := r.writeTree(tree)
	if err != nil {
		return "", err
	}
	return r.commit(branch, h, []plumbing.Hash{base.Hash}, by, message)
}

// blobsOf is files as writeTree takes them: each by its stored blob.
func blobsOf(files map[string]entry) map[string]file {
	out := make(map[string]file, len(files))
	for p, e := range files {
		out[p] = file{blob: e.hash, mode: e.mode}
	}
	return out
}

// RemoveBranch removes branch; one that does not exist is ErrNoBranch.
func (r *Repo) RemoveBranch(branch string) error {
	if _, err := r.Head(branch); err != nil {
		return err
	}
	return r.st.RemoveReference(branchRef(branch))
}
