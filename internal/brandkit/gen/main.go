// Command gen writes what the themes of internal/brandkit generate: the
// brand kit in the pod files, the web UI's rules for the themes other than
// its own, and the theme the sample pages carry inline. Run it with
//
//	go generate ./internal/brandkit
//
// from anywhere in the repository; it finds the root from go.mod.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/nebari-dev/javo/internal/brandkit"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "brandkit:", err)
		os.Exit(1)
	}
}

func run() error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	kit := filepath.Join(root, brandkit.KitDir)
	// The kit is only what the themes generate: a file of a theme that is
	// gone goes too.
	if err := os.RemoveAll(kit); err != nil {
		return err
	}
	for name, content := range brandkit.Files() {
		if err := write(filepath.Join(kit, filepath.FromSlash(name)), content); err != nil {
			return err
		}
	}
	if err := write(filepath.Join(root, brandkit.UICSSFile), brandkit.UICSS()); err != nil {
		return err
	}
	for _, f := range brandkit.InlineFiles {
		p := filepath.Join(root, f)
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		page, err := brandkit.Inlined(string(raw))
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		if err := write(p, page); err != nil {
			return err
		}
	}
	return nil
}

func write(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

// repoRoot is the nearest folder above the working directory with a go.mod.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", fmt.Errorf("no go.mod above the working directory")
		}
		dir = up
	}
}
