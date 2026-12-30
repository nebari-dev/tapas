package model

import "strings"

// MaxToolsPath is the longest App.ToolsPath.
const MaxToolsPath = 200

// ValidToolsPath reports whether p may be an app's ToolsPath: an absolute
// path of the app's own address, at most MaxToolsPath bytes of letters,
// digits and "-._~/", with no empty, "." or ".." segment. Nothing in it can
// name another host, leave the app's prefix, or carry a query, a fragment
// or an encoded character.
func ValidToolsPath(p string) bool {
	if len(p) < 2 || len(p) > MaxToolsPath || p[0] != '/' {
		return false
	}
	if strings.ContainsFunc(p, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~/", r))
	}) {
		return false
	}
	segs := strings.Split(p[1:], "/")
	for i, s := range segs {
		if s == "." || s == ".." || s == "" && i < len(segs)-1 {
			return false
		}
	}
	return true
}
