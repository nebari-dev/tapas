package bundle

import (
	"crypto/sha256"
	"fmt"
	"sort"
)

// tagOf is the bundle's tag as nebi computes it (nebi
// internal/contenthash.HashBundle at v0.16): "sha-" and the first 12 hex
// digits of a SHA-256 over pixi.toml, pixi.lock and each asset's path and
// digest, sorted. Any changed file gives a new tag.
func tagOf(pixiToml, pixiLock []byte, assets []File) string {
	h := sha256.New()
	h.Write(pixiToml)
	h.Write([]byte("\n---\n"))
	h.Write(pixiLock)
	if len(assets) > 0 {
		cp := append([]File(nil), assets...)
		sort.Slice(cp, func(i, j int) bool {
			if cp[i].Path != cp[j].Path {
				return cp[i].Path < cp[j].Path
			}
			return cp[i].Digest < cp[j].Digest
		})
		h.Write([]byte("\n---assets---\n"))
		for _, a := range cp {
			h.Write([]byte(a.Path))
			h.Write([]byte{0})
			h.Write([]byte(a.Digest))
			h.Write([]byte{0})
		}
	}
	return fmt.Sprintf("sha-%x", h.Sum(nil)[:6])
}
