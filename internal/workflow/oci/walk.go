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

// walk lists the files of src a bundle carries, sorted by path: every
// regular file except .git and .pixi, the include filter, every
// .gitignore and the exclude filter, plus pixi.toml and pixi.lock always.
// Links, devices and pipes are left out, never followed. It stops with
// ErrTooLarge as soon as the files pass limits.
func walk(src fs.FS, f filters, limits Limits) ([]entry, error) {
	ignores := gitignores{}
	if err := ignores.load(src, "."); err != nil {
		return nil, err
	}
	var out []entry
	var total int64
	err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if dropped[d.Name()] {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if ignores.ignored(p, true) {
				return fs.SkipDir
			}
			return ignores.load(src, p)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if p != "pixi.toml" && p != "pixi.lock" {
			if len(f.include) > 0 && !matchAny(f.include, p) ||
				ignores.ignored(p, false) || matchAny(f.exclude, p) {
				return nil
			}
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
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out, nil
}
