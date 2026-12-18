package bundle

// The folder walk is ported from nebi internal/oci/walker.go and
// bundleconfig.go at v0.16 (07d490b5e69d6011965f4044c32693453954d212),
// Apache-2.0: the same folder gives the same files, so the same tag, as
// `nebi publish`.

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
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
	sc := bufio.NewScanner(bytes.NewReader(b))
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

func ignored(rules []ignoreRule, p string, isDir bool) bool {
	out := false
	for _, r := range rules {
		if r.dirOnly && !isDir {
			continue
		}
		if r.matches(p) {
			out = !r.negate
		}
	}
	return out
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

// walk lists the files of src a bundle carries, sorted by path: every
// regular file except .git and .pixi, the include filter, the top
// .gitignore and the exclude filter, plus pixi.toml and pixi.lock always.
// Links, devices and pipes are left out, never followed. It stops with
// ErrTooLarge as soon as the files pass limits.
func walk(src fs.FS, f filters, limits Limits) ([]entry, error) {
	gi, err := fs.ReadFile(src, ".gitignore")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read .gitignore: %w", err)
	}
	rules := parseGitignore(gi)
	var out []entry
	var total int64
	err = fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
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
			if ignored(rules, p, true) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if p != "pixi.toml" && p != "pixi.lock" {
			if len(f.include) > 0 && !matchAny(f.include, p) ||
				ignored(rules, p, false) || matchAny(f.exclude, p) {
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
