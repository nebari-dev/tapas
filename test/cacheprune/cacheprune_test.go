// Package cacheprune tests scripts/build/prune-caches.sh, which CI runs on
// main after saving a Go cache under a key of its own commit: it deletes the
// entries of the same cache that main saved before it, so the repository's
// Actions cache keeps one entry per cache. GitHub's API is a fake gh on the
// PATH that answers the listing from a file and logs every call.
package cacheprune

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const fakeGH = `#!/bin/sh
[ "$1" = api ] || { echo "unexpected gh $*" >&2; exit 2; }
shift
echo "$*" >> "$FAKE/calls"
case "$*" in
  "-X DELETE "*) exit 0 ;;
  *"/actions/caches?"*) cat "$FAKE/caches.json" ;;
  *) echo "unexpected call $*" >&2; exit 2 ;;
esac
`

func entry(id, key, ref, created string) string {
	return `{"id":` + id + `,"key":"` + key + `","ref":"` + ref + `","created_at":"` + created + `"}`
}

func prune(t *testing.T, entries []string, prefix, keep string) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fakeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	list := `{"total_count":` + strconv.Itoa(len(entries)) + `,"actions_caches":[` + strings.Join(entries, ",") + `]}`
	if err := os.WriteFile(filepath.Join(dir, "caches.json"), []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "build", "prune-caches.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script, prefix, keep)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "FAKE="+dir, "GITHUB_REPOSITORY=org/javo")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("prune-caches.sh failed: %v\n%s", err, out)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "calls"))
	var deleted []string
	for _, c := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if id, ok := strings.CutPrefix(c, "-X DELETE repos/org/javo/actions/caches/"); ok {
			deleted = append(deleted, id)
		}
	}
	return string(raw), deleted
}

const mainRef = "refs/heads/main"

func TestDeletesTheEntriesMainSavedBeforeTheKeptOne(t *testing.T) {
	calls, deleted := prune(t, []string{
		entry("1", "go-test-Linux-aaa-2026-W50", mainRef, "2026-12-10T10:00:00Z"),
		entry("2", "go-test-Linux-bbb-c1", mainRef, "2026-12-18T10:00:00Z"),
		entry("3", "go-test-Linux-bbb-c2", mainRef, "2026-12-18T11:00:00Z"),
	}, "go-test-Linux-", "go-test-Linux-bbb-c2")
	if strings.Join(deleted, " ") != "1 2" {
		t.Fatalf("deleted %v, want 1 2; calls:\n%s", deleted, calls)
	}
	if !strings.Contains(calls, "repos/org/javo/actions/caches?key=go-test-Linux-&ref=refs/heads/main") {
		t.Errorf("did not list main's caches by the prefix; calls:\n%s", calls)
	}
}

// A run of a later commit may have saved after this one; its entry stays.
func TestKeepsEntriesSavedAfterTheKeptOne(t *testing.T) {
	_, deleted := prune(t, []string{
		entry("2", "go-test-Linux-bbb-c1", mainRef, "2026-12-18T10:00:00Z"),
		entry("3", "go-test-Linux-bbb-c2", mainRef, "2026-12-18T11:00:00Z"),
	}, "go-test-Linux-", "go-test-Linux-bbb-c1")
	if len(deleted) != 0 {
		t.Fatalf("deleted %v, want nothing", deleted)
	}
}

// When the save did not happen, nothing is known to replace the old entries.
func TestDeletesNothingWhenTheKeptEntryIsMissing(t *testing.T) {
	_, deleted := prune(t, []string{
		entry("1", "go-test-Linux-bbb-c1", mainRef, "2026-12-18T10:00:00Z"),
	}, "go-test-Linux-", "go-test-Linux-bbb-c2")
	if len(deleted) != 0 {
		t.Fatalf("deleted %v, want nothing", deleted)
	}
}

func TestLeavesOtherRefsAndOtherKeysAlone(t *testing.T) {
	_, deleted := prune(t, []string{
		entry("1", "go-test-Linux-bbb-c1", "refs/pull/7/merge", "2026-12-18T09:00:00Z"),
		entry("2", "go-test-bins-Linux-x", mainRef, "2026-12-18T09:00:00Z"),
		entry("3", "go-test-Linux-bbb-c2", mainRef, "2026-12-18T11:00:00Z"),
	}, "go-test-Linux-", "go-test-Linux-bbb-c2")
	if len(deleted) != 0 {
		t.Fatalf("deleted %v, want nothing", deleted)
	}
}
