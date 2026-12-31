package storage_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// A file row says who and how much, never which file: a path names what a
// person keeps, and the audit trail is read by more people than the owner.
func TestFileAuditRowsCarryNoPath(t *testing.T) {
	t.Parallel()
	const marker = "marker-4711"
	file := "/" + marker + "/" + marker + ".txt"
	tests := []struct {
		name   string
		action string
		bytes  string
		do     func(f *apitest.Fixture) int
	}{
		{"read", "file.read", `{"bytes":5}`, func(f *apitest.Fixture) int {
			return f.Do(http.MethodGet, "/api/files/raw?path="+file, "", f.Session(apitest.AliceID)).Code
		}},
		{"save", "file.save", `{"bytes":5}`, func(f *apitest.Fixture) int {
			return putFile(f, f.Session(apitest.AliceID), "/api/files/raw?path="+file, "hello", map[string]string{"If-Match": `"1-1"`}).Code
		}},
		{"create", "file.create", `{"bytes":5}`, func(f *apitest.Fixture) int {
			return putFile(f, f.Session(apitest.AliceID), "/api/files/raw?path="+file, "hello", map[string]string{"If-None-Match": "*"}).Code
		}},
		{"delete", "file.delete", `{"bytes":5}`, func(f *apitest.Fixture) int {
			return f.Do(http.MethodDelete, "/api/files/raw?path="+file, "", f.Session(apitest.AliceID)).Code
		}},
		{"delete a folder", "file.delete_folder", "{}", func(f *apitest.Fixture) int {
			return f.Do(http.MethodDelete, "/api/files/folder?path=/"+marker+"/"+marker, "", f.Session(apitest.AliceID)).Code
		}},
		{"archive upload", "file.upload", `{"bytes":5}`, func(f *apitest.Fixture) int {
			return putArchive(f, f.Session(apitest.AliceID), "", "/api/files/archive?path=/"+marker+"/"+marker, "hello").Code
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := apitest.New(t, apitest.Options{Files: &apitest.StubFilesLister{Content: "hello", SavedAt: savedAt}})
			if code := tt.do(f); code >= 300 {
				t.Fatalf("got %d", code)
			}
			events := fileEvents(t, f)
			if len(events) != 1 || events[0].Action != tt.action {
				t.Fatalf("audit = %+v", events)
			}
			e := events[0]
			if e.ObjectName != "" {
				t.Errorf("ObjectName = %q, want empty", e.ObjectName)
			}
			if string(e.Detail) != tt.bytes {
				t.Errorf("Detail = %s, want %s", e.Detail, tt.bytes)
			}
			if row := fmt.Sprintf("%+v %s", e, e.Detail); strings.Contains(row, marker) {
				t.Errorf("the row holds the path: %s", row)
			}
		})
	}
}
