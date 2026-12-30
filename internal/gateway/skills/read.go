package skills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/skillmd"
)

// Folders are where in a person's home the chat's pi finds their own
// skills: pi's agent folder, and the Agent Skills folder every agent shares
// (pi 1.4.0, docs/skills.md). pi also loads a project folder's skills, once
// that folder is trusted, which the chat never asks; Tapas lists these two.
var Folders = []string{".pi/agent/skills", ".agents/skills"}

// Limits on what Tapas reads of a home's skills. A skill folder is found up
// to maxDepth folders below one of Folders, listing at most maxListed
// folders and finding at most maxSkills; pi skips folders whose name starts
// with a dot, and node_modules, and so does Tapas. A skill is read whole up
// to MaxFiles files and MaxBytes together, each at most maxFileDepth
// folders deep; SKILL.md up to MaxText.
const (
	maxDepth     = 3
	maxListed    = 200
	maxSkills    = 100
	MaxFiles     = 64
	MaxBytes     = 1 << 20
	MaxText      = 256 << 10
	maxFileDepth = 8
	// listBudget is the most one listing reads of all skills together; the
	// skills past it are listed unchecked, and each still opens on its own.
	listBudget = 16 << 20
)

// tooLarge is MaxBytes and MaxFiles in words, for MsgSkillTooLarge.
var tooLarge = "1 MiB in " + strconv.Itoa(MaxFiles) + " files, SKILL.md up to 256 KiB"

// errTooLarge is a skill past the limits: it is listed, not read.
var errTooLarge = errors.New("skill too large to read whole")

// skillFolder is where p is among Folders: the folder, and true when p is a
// clean path strictly inside it, no deeper than a skill is found.
func skillFolder(p string) (string, bool) {
	if p == "" || path.IsAbs(p) || path.Clean(p) != p || strings.ContainsRune(p, 0) || !fs.ValidPath(p) {
		return "", false
	}
	for _, f := range Folders {
		if rest, ok := strings.CutPrefix(p, f+"/"); ok && rest != "" && strings.Count(rest, "/") < maxDepth {
			for _, name := range strings.Split(rest, "/") {
				if strings.HasPrefix(name, ".") || name == "node_modules" {
					return "", false
				}
			}
			return f, true
		}
	}
	return "", false
}

// find is the skill folders of the home h, as paths in it, sorted: each
// folder under Folders that holds a file SKILL.md, with no folder below it
// looked at, as pi finds them. A folder too crowded to list is passed
// over; a listing that fails for any other reason fails it.
func find(h fs.FS) ([]string, error) {
	var out []string
	listed := 0
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		if listed >= maxListed || len(out) >= maxSkills {
			return nil
		}
		listed++
		entries, err := fs.ReadDir(h, dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case errors.Is(err, files.ErrFolderTooLarge):
			// Too crowded to list whole: passed over, so it hides no
			// skill elsewhere.
			slog.Warn("skills.folder_too_large", "folder", dir)
			return nil
		}
		if err != nil {
			return err
		}
		if depth > 0 && slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == "SKILL.md" && !e.IsDir() }) {
			out = append(out, dir)
			return nil
		}
		if depth == maxDepth {
			return nil
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" {
				continue
			}
			if err := walk(dir+"/"+e.Name(), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	for _, f := range Folders {
		if err := walk(f, 0); err != nil {
			return nil, err
		}
	}
	slices.Sort(out)
	return out, nil
}

// folder is a skill's files as Tapas read them: each file's content by its
// path in the folder, and the digest of them all.
type folder struct {
	Files  map[string][]byte
	Digest string
}

// readFolder reads the skill folder root of userID's home whole, within
// the limits: errTooLarge past them, fs.ErrNotExist when there is no
// SKILL.md. Links are never followed: a home's listing leaves them out.
func readFolder(ctx context.Context, r files.FolderReader, userID, root string) (folder, error) {
	h := files.HomeFS(ctx, r, userID, root)
	type entry struct {
		path string
		size int64
	}
	var list []entry
	var total int64
	err := fs.WalkDir(h, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if strings.Count(p, "/") >= maxFileDepth {
				return errTooLarge
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		list = append(list, entry{p, info.Size()})
		if len(list) > MaxFiles || total > MaxBytes || (p == "SKILL.md" && info.Size() > MaxText) {
			return errTooLarge
		}
		return nil
	})
	if errors.Is(err, files.ErrFolderTooLarge) {
		err = errTooLarge
	}
	if err != nil {
		return folder{}, err
	}
	if !slices.ContainsFunc(list, func(e entry) bool { return e.path == "SKILL.md" }) {
		return folder{}, fs.ErrNotExist
	}
	out := folder{Files: make(map[string][]byte, len(list))}
	for _, e := range list {
		b, err := readFile(h, e.path, e.size)
		if err != nil {
			return folder{}, err
		}
		out.Files[e.path] = b
	}
	out.Digest = digest(out.Files)
	return out, nil
}

// readFile reads name of h, which its listing says is size bytes: a file
// that grew since is too large.
func readFile(h fs.FS, name string, size int64) ([]byte, error) {
	f, err := h.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > size {
		return nil, errTooLarge
	}
	return b, nil
}

// digest is the sha256 of a skill's files: each path, its length and its
// content, in path order.
func digest(fileset map[string][]byte) string {
	paths := make([]string, 0, len(fileset))
	for p := range fileset {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	h := sha256.New()
	for _, p := range paths {
		b := fileset[p]
		h.Write([]byte(p + "\x00" + strconv.Itoa(len(b)) + "\x00"))
		h.Write(b)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// front is the name and description SKILL.md gives, or the folder's name
// and why it does not read.
func front(p string, text []byte) (name, description, problem string) {
	f, err := skillmd.Parse(text)
	if err != nil {
		return path.Base(p), "", err.Error()
	}
	return f.Name, f.Description, ""
}
