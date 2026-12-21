package oci

// The folder walk is ported from nebi internal/oci/walker.go and
// bundleconfig.go at v0.16 (07d490b5e69d6011965f4044c32693453954d212),
// Apache-2.0: the same folder gives the same files, so the same tag, as
// `nebi publish`, unless it has a .gitignore below its top or one that starts
// with a byte order mark (see gitignores).

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/pelletier/go-toml/v2"
)

// dropped names never go into a bundle, at any depth, folder or file
// (.git is a file in a worktree).
var dropped = map[string]bool{".git": true, ".pixi": true}

// filters are [tool.nebi.bundle] include and exclude in pixi.toml,
// doublestar globs.
type filters struct{ include, exclude []string }

func readFilters(pixiToml []byte) (filters, error) {
	var doc struct {
		Tool struct {
			Nebi struct {
				Bundle struct {
					Include []string `toml:"include"`
					Exclude []string `toml:"exclude"`
				} `toml:"bundle"`
			} `toml:"nebi"`
		} `toml:"tool"`
	}
	if err := toml.Unmarshal(pixiToml, &doc); err != nil {
		return filters{}, fmt.Errorf("%w: pixi.toml: %v", ErrInvalid, err)
	}
	f := filters{include: doc.Tool.Nebi.Bundle.Include, exclude: doc.Tool.Nebi.Bundle.Exclude}
	for _, g := range append(append([]string(nil), f.include...), f.exclude...) {
		if !doublestar.ValidatePattern(g) {
			return filters{}, fmt.Errorf("%w: [tool.nebi.bundle] glob %q", ErrInvalid, g)
		}
	}
	return f, nil
}

func matchAny(globs []string, p string) bool {
	for _, g := range globs {
		if ok, _ := doublestar.Match(g, p); ok {
			return true
		}
		if ok, _ := doublestar.Match(g, path.Base(p)); ok {
			return true
		}
	}
	return false
}

// ignoreRule is one line of the folder's top .gitignore.
type ignoreRule struct {
	negate, dirOnly, anchored bool
	pattern                   string
}

func parseGitignore(b []byte) []ignoreRule {
	var rules []ignoreRule
	// Git skips a byte order mark; nebi does not, and so misses the first rule.
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	sc := bufio.NewScanner(bytes.NewReader(b))
	// No line can be longer than the file, so none is dropped as too long.
	sc.Buffer(make([]byte, 0, 4096), maxGitignoreBytes+1)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var r ignoreRule
		if strings.HasPrefix(line, "!") {
			r.negate, line = true, line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly, line = true, strings.TrimSuffix(line, "/")
		}
		if strings.HasPrefix(line, "/") {
			r.anchored, line = true, strings.TrimPrefix(line, "/")
		} else if strings.Contains(line, "/") {
			r.anchored = true
		}
		r.pattern = line
		rules = append(rules, r)
	}
	return rules
}

func (r ignoreRule) matches(p string) bool {
	parts := strings.Split(p, "/")
	if r.anchored {
		if ok, _ := doublestar.Match(r.pattern, p); ok {
			return true
		}
		for i := 1; i < len(parts); i++ {
			if ok, _ := doublestar.Match(r.pattern, strings.Join(parts[:i], "/")); ok {
				return true
			}
		}
		return false
	}
	if ok, _ := doublestar.Match(r.pattern, path.Base(p)); ok {
		return true
	}
	for i := range parts {
		if ok, _ := doublestar.Match(r.pattern, strings.Join(parts[i:], "/")); ok {
			return true
		}
		if ok, _ := doublestar.Match(r.pattern, parts[i]); ok {
			return true
		}
	}
	return false
}

// entry is one file the walk keeps.
type entry struct {
	path string
	size int64
}

// gitignores holds the rules of each folder's .gitignore, by folder ("" is
// the top). Beyond nebi, which reads only the top one: a file a publisher
// ignores in a subfolder must not be published either. A folder with no
// .gitignore below its top gets the same files, and tag, as nebi gives it.
type gitignores map[string][]ignoreRule

// maxGitignoreBytes bounds one .gitignore read.
const maxGitignoreBytes = 1 << 20

// load reads the .gitignore of folder dir of src, if there is one.
func (g gitignores) load(src fs.FS, dir string) error {
	name := path.Join(dir, ".gitignore")
	f, err := src.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxGitignoreBytes+1))
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	if len(b) > maxGitignoreBytes {
		return fmt.Errorf("%w: %s is over %d bytes", ErrTooLarge, name, maxGitignoreBytes)
	}
	if rules := parseGitignore(b); len(rules) > 0 {
		key := dir
		if key == "." {
			key = ""
		}
		g[key] = rules
	}
	return nil
}

// ignored reports whether p is ignored: the rules of each folder above it,
// the top first, each relative to its folder, a later match winning.
func (g gitignores) ignored(p string, isDir bool) bool {
	out := false
	apply := func(dir, rel string) {
		for _, r := range g[dir] {
			if r.dirOnly && !isDir {
				continue
			}
			if r.matches(rel) {
				out = !r.negate
			}
		}
	}
	apply("", p)
	for i := 0; i < len(p); i++ {
		if p[i] == '/' {
			apply(p[:i], p[i+1:])
		}
	}
	return out
}

// Pruner decides, as a walk goes down a folder, what a bundle leaves out,
// so a walk never enters a folder whose files would all be left out: .git
// and .pixi, a folder a .gitignore ignores, and one a [tool.nebi.bundle]
// exclude glob ending in /** covers. It reads each folder's .gitignore as
// the walk enters it. Every walk of a folder to publish (the bundle's,
// workflow.Read's) prunes with it, so none lists what is left out.
type Pruner struct {
	src     fs.FS
	f       filters
	ignores gitignores
}

// NewPruner is the pruner of src: its pixi.toml's filters, if it has one,
// and its top .gitignore.
func NewPruner(src fs.FS) (*Pruner, error) {
	pr := &Pruner{src: src, ignores: gitignores{}}
	b, err := fs.ReadFile(src, "pixi.toml")
	switch {
	case err == nil:
		if pr.f, err = readFilters(b); err != nil {
			return nil, err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return nil, err
	}
	if err := pr.ignores.load(src, "."); err != nil {
		return nil, err
	}
	return pr, nil
}

// SkipDir reports whether the walk leaves folder p (not ".") out without
// entering it; otherwise it reads p's .gitignore for what is below.
func (pr *Pruner) SkipDir(p string) (bool, error) {
	if dropped[path.Base(p)] || pr.ignores.ignored(p, true) || pr.excludesAll(p) {
		return true, nil
	}
	return false, pr.ignores.load(pr.src, p)
}

// Keeps reports whether the file p, in a folder the walk entered, goes
// into the bundle (when it is a regular file): pixi.toml and pixi.lock
// always; another file unless .git or .pixi names it, the include filter
// leaves it out, or a .gitignore or the exclude filter does.
func (pr *Pruner) Keeps(p string) bool {
	if p == "pixi.toml" || p == "pixi.lock" {
		return true
	}
	return !dropped[path.Base(p)] && !(len(pr.f.include) > 0 && !matchAny(pr.f.include, p)) &&
		!pr.ignores.ignored(p, false) && !matchAny(pr.f.exclude, p)
}

// excludesAll reports whether an exclude glob covers every path below
// folder p: one ending in /** whose rest matches p. Only such a glob is
// pruned on, so a pruned folder holds nothing the files' own matching
// (matchAny) would keep.
func (pr *Pruner) excludesAll(p string) bool {
	for _, g := range pr.f.exclude {
		if base, ok := strings.CutSuffix(g, "/**"); ok {
			if m, _ := doublestar.Match(base, p); m {
				return true
			}
		}
	}
	return false
}

// walk lists the files of src a bundle carries, sorted by path: every
// regular file the pruner keeps, links, devices and pipes left out, never
// followed; and what it leaves out (left), a pruned folder as <name>/ and
// never entered. It stops with ErrTooLarge as soon as the files, or the
// folders entered, pass limits, and with ErrTooSlow once it has taken
// limits.Walk.
func walk(src fs.FS, limits Limits) (out []entry, left []string, err error) {
	pr, err := NewPruner(src)
	if err != nil {
		return nil, nil, err
	}
	start := time.Now()
	var total int64
	folders := 0
	err = fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if limits.Walk > 0 && time.Since(start) > limits.Walk {
			return fmt.Errorf("%w: reading the folder took longer than %s", ErrTooSlow, limits.Walk)
		}
		if p == "." {
			return nil
		}
		if d.IsDir() {
			skip, err := pr.SkipDir(p)
			switch {
			case err != nil:
				return err
			case skip:
				left = append(left, p+"/")
				return fs.SkipDir
			}
			if folders++; folders > limits.Files {
				return fmt.Errorf("%w: more than %d folders", ErrTooLarge, limits.Files)
			}
			return nil
		}
		if !d.Type().IsRegular() || !pr.Keeps(p) {
			left = append(left, p)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		switch {
		case len(out)+1 > limits.Files:
			return fmt.Errorf("%w: more than %d files", ErrTooLarge, limits.Files)
		case info.Size() > limits.FileBytes:
			return fmt.Errorf("%w: %s is over %d bytes", ErrTooLarge, p, limits.FileBytes)
		case total > limits.TotalBytes:
			return fmt.Errorf("%w: the files are over %d bytes together", ErrTooLarge, limits.TotalBytes)
		}
		out = append(out, entry{path: p, size: info.Size()})
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	sort.Strings(left)
	return out, left, nil
}
