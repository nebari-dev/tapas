package storage_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
)

func TestDeleteRemovesTheFileAndAuditsIt(t *testing.T) {
	t.Parallel()
	l := &apitest.StubFilesLister{Content: "old\n"}
	f := apitest.New(t, apitest.Options{Files: l})
	w := f.Do(http.MethodDelete, "/api/files/raw?path=/notes//a.py", "", f.Session(apitest.AliceID))
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
	if len(l.Deleted) != 1 || l.Deleted[0] != apitest.AliceID+":notes/a.py" {
		t.Fatalf("deleted %q", l.Deleted)
	}
	events := fileEvents(t, f)
	if len(events) != 1 || events[0].Action != "file.delete" || events[0].Actor != apitest.AliceID || events[0].Via != "session" ||
		events[0].ObjectOwner != apitest.AliceID {
		t.Fatalf("audit = %+v", events)
	}
}

func TestDeleteExplainsWhatWentWrongAndAuditsNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err    error
		status int
		title  string
	}{
		{files.ErrNotFound, http.StatusNotFound, reasons.Msg(reasons.MsgFileNotFound)},
		{files.ErrHomeStarting, http.StatusServiceUnavailable, ""},
		{files.ErrHomeBusy, http.StatusConflict, ""},
		{errors.New("dial tcp 10.0.0.5:5572: refused"), http.StatusInternalServerError, reasons.Msg(reasons.MsgServerError)},
	} {
		f := apitest.New(t, apitest.Options{Files: &apitest.StubFilesLister{DeleteErr: tc.err}})
		w := f.Do(http.MethodDelete, "/api/files/raw?path=a.py", "", f.Session(apitest.AliceID))
		if w.Code != tc.status || strings.Contains(w.Body.String(), "10.0.0.5") ||
			tc.title != "" && apitest.DecodeFilesBody(t, w)["title"] != tc.title {
			t.Errorf("%v: got %d %s", tc.err, w.Code, w.Body)
		}
		if events := fileEvents(t, f); len(events) != 0 {
			t.Errorf("%v: audited %+v", tc.err, events)
		}
	}
}

func TestDeleteStaysInTheCallersHome(t *testing.T) {
	t.Parallel()
	l := &apitest.StubFilesLister{}
	f := apitest.New(t, apitest.Options{Files: l})
	alice := f.Session(apitest.AliceID)
	for p, want := range map[string]int{
		"../bob/a.py": http.StatusBadRequest, "a/../../bob/a.py": http.StatusBadRequest, "%2e%2e/bob/a.py": http.StatusBadRequest,
		"": http.StatusNotFound, "/": http.StatusNotFound,
	} {
		if w := f.Do(http.MethodDelete, "/api/files/raw?path="+p, "", alice); w.Code != want {
			t.Errorf("%q: got %d %s, want %d", p, w.Code, w.Body, want)
		}
	}
	if len(l.Deleted) != 0 {
		t.Fatalf("deleted %q", l.Deleted)
	}
}

// Another site's page cannot make the browser delete, and signing in is needed.
func TestDeleteNeedsTheUIsHeaderAndASession(t *testing.T) {
	t.Parallel()
	l := &apitest.StubFilesLister{}
	f := apitest.New(t, apitest.Options{Files: l})
	r := httptest.NewRequest(http.MethodDelete, "/api/files/raw?path=a.py", nil)
	r.AddCookie(f.Session(apitest.AliceID))
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("without the header: %d", w.Code)
	}
	if w := f.Do(http.MethodDelete, "/api/files/raw?path=a.py", "", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("anonymous: %d", w.Code)
	}
	if len(l.Deleted) != 0 {
		t.Fatalf("deleted %q", l.Deleted)
	}
}

// The folder's cached listing would still show the file.
func TestDeleteDropsCachedListings(t *testing.T) {
	t.Parallel()
	l := &apitest.StubFilesLister{Entries: []files.Entry{{Name: "a.py", Size: 1}}}
	f := apitest.New(t, apitest.Options{Files: l})
	alice := f.Session(apitest.AliceID)
	f.Do(http.MethodGet, "/api/files?path=notes", "", alice)
	f.Do(http.MethodDelete, "/api/files/raw?path=notes/a.py", "", alice)
	f.Do(http.MethodGet, "/api/files?path=notes", "", alice)
	if l.Calls != 2 {
		t.Fatalf("listed %d times, want the folder listed again after the delete", l.Calls)
	}
}
