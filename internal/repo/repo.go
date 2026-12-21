// Package repo is the Git repository Tapas keeps for an app that people edit
// together: its live version, the drafts people push and the history. It
// works on a repository held in memory (go-git's memory storage) that the
// caller loads from the store and whose changes it saves back; nothing here
// touches a disk or runs git.
package repo

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/nebari-dev/javo/internal/model"
)

// Live is the branch the live app runs from.
const Live = model.LiveBranch

// Limits of what a repository holds.
const (
	MaxFileBytes  = 10 << 20
	MaxFiles      = 5000
	MaxTotalBytes = 100 << 20
)

var (
	// ErrTooLarge is a file, or a whole folder or repository, over the limits.
	ErrTooLarge = errors.New("repo: too large")
	// ErrEmpty is a folder with no file to keep.
	ErrEmpty = errors.New("repo: no files")
	// ErrNoBranch is a branch the repository does not have.
	ErrNoBranch = errors.New("repo: no such branch")
)

// Signature is who made a commit: the person (an identity name, which
// attribution goes by) and the name shown for them, and when.
type Signature struct {
	Person string
	Name   string
	When   time.Time
}

func (s Signature) git() object.Signature {
	return object.Signature{Name: s.Name, Email: s.Person, When: s.When}
}

// Object is one stored Git object: its hash, its type and its content.
type Object struct {
	Hash string
	Type plumbing.ObjectType
	Data []byte
}

// RefUpdate is a branch that moved: Old is empty for a new branch, New for
// one removed.
type RefUpdate struct {
	Name, Old, New string
}

// Repo is a repository held in memory, with what it held when loaded so its
// changes can be told apart.
type Repo struct {
	st     *memory.Storage
	loaded map[plumbing.Hash]bool
	refs   map[string]string
}

// New is an empty repository.
func New() *Repo {
	return &Repo{st: memory.NewStorage(), loaded: map[plumbing.Hash]bool{}, refs: map[string]string{}}
}

// Load is the repository holding objects, with refs (full names to hashes)
// as its branches. HEAD points at the live branch.
func Load(objects []Object, refs map[string]string) (*Repo, error) {
	r := New()
	for _, o := range objects {
		obj := r.st.NewEncodedObject()
		obj.SetType(o.Type)
		obj.SetSize(int64(len(o.Data)))
		w, err := obj.Writer()
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(o.Data); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
		h, err := r.st.SetEncodedObject(obj)
		if err != nil {
			return nil, err
		}
		if h.String() != o.Hash {
			return nil, fmt.Errorf("repo: object %s does not hash to its name", o.Hash)
		}
		r.loaded[h] = true
	}
	for name, hash := range refs {
		if err := r.st.SetReference(plumbing.NewHashReference(plumbing.ReferenceName(name), plumbing.NewHash(hash))); err != nil {
			return nil, err
		}
		r.refs[name] = hash
	}
	return r, r.st.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, branchRef(Live)))
}

func branchRef(branch string) plumbing.ReferenceName { return plumbing.NewBranchReferenceName(branch) }

// Changes are the objects added since the load that a branch reaches (no
// other is ever kept) and the branches moved.
func (r *Repo) Changes() ([]Object, []RefUpdate) {
	reach, _ := r.reachable()
	var objects []Object
	for h, obj := range r.st.Objects {
		if r.loaded[h] || !reach[h] {
			continue
		}
		rd, err := obj.Reader()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(rd)
		_ = rd.Close()
		if err != nil {
			continue
		}
		objects = append(objects, Object{Hash: h.String(), Type: obj.Type(), Data: data})
	}
	sort.Slice(objects, func(i, j int) bool { return objects[i].Hash < objects[j].Hash })
	now := map[string]string{}
	for name, ref := range r.st.ReferenceStorage {
		if ref.Type() == plumbing.HashReference && name.IsBranch() {
			now[name.String()] = ref.Hash().String()
		}
	}
	var refs []RefUpdate
	for name, hash := range now {
		if r.refs[name] != hash {
			refs = append(refs, RefUpdate{Name: name, Old: r.refs[name], New: hash})
		}
	}
	for name, hash := range r.refs {
		if _, ok := now[name]; !ok {
			refs = append(refs, RefUpdate{Name: name, Old: hash})
		}
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })
	return objects, refs
}

// Head is the commit branch points at.
func (r *Repo) Head(branch string) (string, error) {
	ref, err := r.st.Reference(branchRef(branch))
	if err != nil {
		return "", ErrNoBranch
	}
	return ref.Hash().String(), nil
}

// Branches are the repository's branches (short names) and their commits.
func (r *Repo) Branches() map[string]string {
	out := map[string]string{}
	for name, ref := range r.st.ReferenceStorage {
		if ref.Type() == plumbing.HashReference && name.IsBranch() {
			out[name.Short()] = ref.Hash().String()
		}
	}
	return out
}

// Import makes the files of fsys the first version on the live branch, as by:
// every regular file, kept executable where it was; no hidden file or folder
// (a name starting with "."), link or other special file.
func (r *Repo) Import(fsys fs.FS, by Signature, message string) (string, error) {
	files := map[string]file{}
	total := 0
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Hidden files and folders (.git, .env, .streamlit/secrets.toml and
		// the like) often hold credentials: editors never get them.
		if p != "." && strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if info.Size() > MaxFileBytes {
			return fmt.Errorf("%w: %s is over %d MB", ErrTooLarge, p, MaxFileBytes>>20)
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		if total += len(data); total > MaxTotalBytes || len(files) >= MaxFiles {
			return fmt.Errorf("%w: the folder is over %d MB or %d files", ErrTooLarge, MaxTotalBytes>>20, MaxFiles)
		}
		mode := filemode.Regular
		if info.Mode().Perm()&0o111 != 0 {
			mode = filemode.Executable
		}
		files[p] = file{data: data, mode: mode}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", ErrEmpty
	}
	tree, err := r.writeTree(files)
	if err != nil {
		return "", err
	}
	return r.commit(Live, tree, nil, by, message)
}

// file is one file of a tree being written.
type file struct {
	data []byte
	mode filemode.FileMode
	// blob, when set, is the file's stored blob: data is then not read.
	blob plumbing.Hash
}

// writeTree stores files (paths to contents) as blobs and trees and returns
// the root tree.
func (r *Repo) writeTree(files map[string]file) (plumbing.Hash, error) {
	type dir struct {
		files map[string]file
		dirs  map[string]*dir
	}
	newDir := func() *dir { return &dir{files: map[string]file{}, dirs: map[string]*dir{}} }
	root := newDir()
	for p, f := range files {
		parts := strings.Split(p, "/")
		d := root
		for _, part := range parts[:len(parts)-1] {
			if d.dirs[part] == nil {
				d.dirs[part] = newDir()
			}
			d = d.dirs[part]
		}
		d.files[parts[len(parts)-1]] = f
	}
	var write func(d *dir) (plumbing.Hash, error)
	write = func(d *dir) (plumbing.Hash, error) {
		var entries []object.TreeEntry
		for name, f := range d.files {
			h := f.blob
			if h.IsZero() {
				var err error
				if h, err = r.store(plumbing.BlobObject, f.data); err != nil {
					return plumbing.ZeroHash, err
				}
			}
			entries = append(entries, object.TreeEntry{Name: name, Mode: f.mode, Hash: h})
		}
		for name, sub := range d.dirs {
			h, err := write(sub)
			if err != nil {
				return plumbing.ZeroHash, err
			}
			entries = append(entries, object.TreeEntry{Name: name, Mode: filemode.Dir, Hash: h})
		}
		sort.Sort(object.TreeEntrySorter(entries))
		obj := r.st.NewEncodedObject()
		if err := (&object.Tree{Entries: entries}).Encode(obj); err != nil {
			return plumbing.ZeroHash, err
		}
		return r.st.SetEncodedObject(obj)
	}
	return write(root)
}

func (r *Repo) store(t plumbing.ObjectType, data []byte) (plumbing.Hash, error) {
	obj := r.st.NewEncodedObject()
	obj.SetType(t)
	w, err := obj.Writer()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if _, err := w.Write(data); err != nil {
		return plumbing.ZeroHash, err
	}
	if err := w.Close(); err != nil {
		return plumbing.ZeroHash, err
	}
	return r.st.SetEncodedObject(obj)
}

// commit stores a commit of tree with parents on branch and moves the branch.
func (r *Repo) commit(branch string, tree plumbing.Hash, parents []plumbing.Hash, by Signature, message string) (string, error) {
	c := &object.Commit{Author: by.git(), Committer: by.git(), Message: message, TreeHash: tree, ParentHashes: parents}
	obj := r.st.NewEncodedObject()
	if err := c.Encode(obj); err != nil {
		return "", err
	}
	h, err := r.st.SetEncodedObject(obj)
	if err != nil {
		return "", err
	}
	if err := r.st.SetReference(plumbing.NewHashReference(branchRef(branch), h)); err != nil {
		return "", err
	}
	if _, err := r.st.Reference(plumbing.HEAD); err != nil {
		if err := r.st.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, branchRef(Live))); err != nil {
			return "", err
		}
	}
	return h.String(), nil
}

// ReadFile is the content of the file at p in branch's latest version.
func (r *Repo) ReadFile(branch, p string) ([]byte, error) {
	tree, err := r.tree(branch)
	if err != nil {
		return nil, err
	}
	f, err := tree.File(path.Clean(p))
	if err != nil {
		return nil, err
	}
	rd, err := f.Reader()
	if err != nil {
		return nil, err
	}
	defer rd.Close()
	var buf bytes.Buffer
	_, err = io.Copy(&buf, rd)
	return buf.Bytes(), err
}

func (r *Repo) tree(branch string) (*object.Tree, error) {
	head, err := r.Head(branch)
	if err != nil {
		return nil, err
	}
	c, err := object.GetCommit(r.st, plumbing.NewHash(head))
	if err != nil {
		return nil, err
	}
	return c.Tree()
}

// CommitInfo is what a commit says: its message, who made it and when.
type CommitInfo struct {
	Message string
	Author  Signature
	When    time.Time
	Parents []string
}

// Commit is the commit hash.
func (r *Repo) Commit(hash string) (CommitInfo, error) {
	c, err := object.GetCommit(r.st, plumbing.NewHash(hash))
	if err != nil {
		return CommitInfo{}, err
	}
	info := CommitInfo{Message: c.Message, Author: Signature{Person: c.Author.Email, Name: c.Author.Name, When: c.Author.When}, When: c.Committer.When}
	for _, p := range c.ParentHashes {
		info.Parents = append(info.Parents, p.String())
	}
	return info, nil
}

// Change is the newest commit from hash, along first parents, that is not a
// merge: what a draft last changed itself, where hash may be a merge that
// only brought the draft up to date with the live version. A history of
// merges only answers hash itself.
func (r *Repo) Change(hash string) (CommitInfo, error) {
	c, err := object.GetCommit(r.st, plumbing.NewHash(hash))
	if err != nil {
		return CommitInfo{}, err
	}
	for cur := c; ; {
		if cur.NumParents() < 2 {
			return r.Commit(cur.Hash.String())
		}
		if cur, err = cur.Parent(0); err != nil {
			return r.Commit(hash)
		}
	}
}
