package oci

// Ported from nebi internal/oci/pathsafety.go at v0.16
// (07d490b5e69d6011965f4044c32693453954d212), Apache-2.0, so a bundle
// either tool accepts the other accepts too.

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// windowsReserved are base names refused whatever their extension: the
// files may be pulled on Windows by the nebi CLI.
var windowsReserved = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

var controlChar = regexp.MustCompile(`[\x00-\x1f\x7f]`)

const windowsInvalidChars = `<>:"|?*`

// checkAssetPath refuses an asset path that is empty, absolute, holds a
// "." or ".." segment, a backslash, a control character, a name Windows
// refuses, or is not in its cleaned form, or that names a core file
// (pixi.toml, pixi.lock) in any case.
func checkAssetPath(p string) error {
	if p == "" {
		return fmt.Errorf("empty path")
	}
	if controlChar.MatchString(p) {
		return fmt.Errorf("contains a control character")
	}
	// Beyond nebi: invisible format characters (bidi overrides, zero
	// widths) make a name read as another in a review.
	if strings.IndexFunc(p, func(r rune) bool { return unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) }) >= 0 {
		return fmt.Errorf("contains an invisible format character")
	}
	if len(p) >= 2 && p[1] == ':' || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return fmt.Errorf("absolute path")
	}
	if strings.Contains(p, `\`) {
		return fmt.Errorf("backslash separator")
	}
	if path.Clean(p) != p {
		return fmt.Errorf("not a clean path")
	}
	for _, seg := range strings.Split(p, "/") {
		switch {
		case seg == "" || seg == "." || seg == "..":
			return fmt.Errorf("segment %q", seg)
		case dropped[foldPath(seg)]:
			// Beyond nebi, which never publishes them: git runs what a
			// .git folder says (hooks, core.fsmonitor), and .pixi holds
			// programs that pixi.lock does not list.
			return fmt.Errorf("segment %q is a folder a bundle never carries", seg)
		case strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " "):
			return fmt.Errorf("segment %q ends with a dot or a space", seg)
		case strings.ContainsAny(seg, windowsInvalidChars):
			return fmt.Errorf("segment %q holds a character Windows refuses", seg)
		}
		base, _, _ := strings.Cut(seg, ".")
		if _, reserved := windowsReserved[strings.ToUpper(base)]; reserved {
			return fmt.Errorf("segment %q is a name Windows reserves", seg)
		}
	}
	switch foldPath(p) {
	case "pixi.toml", "pixi.lock":
		return fmt.Errorf("collides with the core file")
	}
	return nil
}

// foldPath is p as a case-insensitive file system sees it.
func foldPath(p string) string { return strings.ToLower(norm.NFC.String(p)) }

// checkAssetPaths runs checkAssetPath on each path and refuses two paths
// that a case-insensitive file system would make one file.
func checkAssetPaths(paths []string) error {
	seen := make(map[string]string, len(paths))
	for _, p := range paths {
		if err := checkAssetPath(p); err != nil {
			return fmt.Errorf("%w: unsafe path %q: %v", ErrInvalid, p, err)
		}
		k := foldPath(p)
		if prev, dup := seen[k]; dup {
			return fmt.Errorf("%w: %q and %q are the same file on a case-insensitive file system", ErrInvalid, p, prev)
		}
		seen[k] = p
	}
	return nil
}
