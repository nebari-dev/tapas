package gateway_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/workload"
)

// uploadFixture is chatFixture with a home behind l, and usage when set.
func uploadFixture(t *testing.T, l *apitest.StubFilesLister, usage *apitest.StubUsage, objs ...any) (*apitest.Fixture, map[string]*fakeBridge) {
	t.Helper()
	return chatFixtureOpts(t, func(o *apitest.Options) {
		o.Files = l
		if usage != nil {
			o.Usage = usage
		}
	}, objs...)
}

// upload sends body as a file called name to conversation id. length is
// the Content-Length sent; -1 sends none.
func upload(f *apitest.Fixture, c *http.Cookie, id, name, body string, length int64) *httptest.ResponseRecorder {
	f.T.Helper()
	r := httptest.NewRequest("PUT", "/api/chat/conversations/"+id+"/uploads?name="+url.QueryEscape(name), strings.NewReader(body))
	r.ContentLength = length
	r.Header.Set("Content-Type", "application/octet-stream")
	r.Header.Set(authn.RequestHeader, "1")
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	return w
}

type uploaded struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// An upload is saved under chat-uploads/<conversation id>/ in the caller's
// own home, by a name made safe, and is audited without its name.
func TestChatUploadSavesTheFileInTheConversationsFolder(t *testing.T) {
	l := &apitest.StubFilesLister{}
	f, bridges := uploadFixture(t, l, nil)
	c := f.LoginAlice()
	w := upload(f, c, chatConv, "sales.csv", "a,b\n1,2\n", 8)
	if w.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	dir := "chat-uploads/" + chatConv
	if got := apitest.Decode[uploaded](t, w); got != (uploaded{Path: dir + "/sales.csv", Name: "sales.csv", Size: 8}) {
		t.Errorf("answer %+v", got)
	}
	if len(l.Puts) != 1 || l.Puts[0] != apitest.LocalAlice()+":"+dir+"/sales.csv:"+itoa(25<<20)+":a,b\n1,2\n" {
		t.Errorf("puts %q", l.Puts)
	}
	if got := bridges[apitest.LocalAlice()].requests(); len(got) != 0 {
		t.Errorf("an upload reached the chat pod: %v", got)
	}
	evs, err := f.Db.Audit().List(context.Background(), 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range evs {
		if e.Action == "file.upload" {
			found = true
			if e.ObjectName != "" || e.ObjectID != chatConv || strings.Contains(string(e.Detail), "sales") {
				t.Errorf("audit names %q, id %q, %s", e.ObjectName, e.ObjectID, e.Detail)
			}
		}
	}
	if !found {
		t.Error("no file.upload audit event")
	}
}

// The name the home gave the file (a number added for a taken name) is the
// one answered.
func TestChatUploadAnswersTheNameTheFileGot(t *testing.T) {
	l := &apitest.StubFilesLister{PutName: "sales-1.csv"}
	f, _ := uploadFixture(t, l, nil)
	w := upload(f, f.LoginAlice(), chatConv, "sales.csv", "x", 1)
	if got := apitest.Decode[uploaded](t, w); w.Code != http.StatusCreated || got.Name != "sales-1.csv" || got.Path != "chat-uploads/"+chatConv+"/sales-1.csv" {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
}

// Only the base name is kept, without leading dots or control characters,
// so a name never climbs out of the folder, hides the file, or breaks the
// message's list of files.
func TestChatUploadMakesTheNameSafe(t *testing.T) {
	for name, want := range map[string]string{
		"../../.ssh/authorized_keys":      "authorized_keys",
		`C:\Users\me\Report Q3.pdf`:       "Report Q3.pdf",
		".bashrc":                         "bashrc",
		"...":                             "file",
		"":                                "file",
		"line\nbreak.txt":                 "linebreak.txt",
		"tab\there\x7f.md":                "tabhere.md",
		"  spaced.txt  ":                  "spaced.txt",
		"\u202Etxt.exe":                   "txt.exe",
		strings.Repeat("a", 300) + ".txt": strings.Repeat("a", 196) + ".txt",
	} {
		l := &apitest.StubFilesLister{}
		f, _ := uploadFixture(t, l, nil)
		w := upload(f, f.LoginAlice(), chatConv, name, "x", 1)
		if w.Code != http.StatusCreated {
			t.Fatalf("%q: %d %s", name, w.Code, w.Body)
		}
		if got := apitest.Decode[uploaded](t, w).Name; got != want {
			t.Errorf("%q saved as %q, want %q", name, got, want)
		}
	}
}

// A file over the limit is refused before anything is written, by its
// Content-Length, and so is an upload that does not say its size.
func TestChatUploadOverTheLimit(t *testing.T) {
	l := &apitest.StubFilesLister{}
	f, _ := chatFixtureOpts(t, func(o *apitest.Options) { o.Files, o.ChatUploadBytes = l, 4 })
	c := f.LoginAlice()
	w := upload(f, c, chatConv, "big.bin", "12345", 5)
	if w.Code != http.StatusRequestEntityTooLarge || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgChatUploadTooLarge, "4 bytes") {
		t.Errorf("over the limit: %d %s", w.Code, w.Body)
	}
	if w := upload(f, c, chatConv, "x.bin", "1234", -1); w.Code != http.StatusLengthRequired {
		t.Errorf("no length: %d %s", w.Code, w.Body)
	}
	if len(l.Puts) != 0 {
		t.Errorf("puts %q", l.Puts)
	}
	l.PutErr = files.ErrTooLarge
	if w := upload(f, c, chatConv, "x.bin", "1234", 4); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("body over the limit: %d %s", w.Code, w.Body)
	}
}

// A home whose size is enforced and has no room is refused before the file
// is written; a write that finds it full is refused the same way.
func TestChatUploadToAFullHome(t *testing.T) {
	l := &apitest.StubFilesLister{}
	home := apitest.HomeOf(apitest.LocalAlice(), func(h *model.Home) { h.Status.SizeEnforced = true })
	u := &apitest.StubUsage{Got: files.HomeUsage{Enforced: true, Used: 20<<30 - 3, Total: 20 << 30}}
	f, _ := uploadFixture(t, l, u, home)
	c := f.LoginAlice()
	w := upload(f, c, chatConv, "a.txt", "1234", 4)
	if w.Code != http.StatusInsufficientStorage || apitest.Decode[apitest.Problem](t, w).Title != reasons.Msg(reasons.MsgChatUploadHomeFull) {
		t.Fatalf("full home: %d %s", w.Code, w.Body)
	}
	if len(l.Puts) != 0 {
		t.Errorf("puts %q", l.Puts)
	}
	if w := upload(f, c, chatConv, "a.txt", "123", 3); w.Code != http.StatusCreated {
		t.Errorf("room for it: %d %s", w.Code, w.Body)
	}
	l.PutErr = files.ErrNoSpace
	if w := upload(f, c, chatConv, "a.txt", "1", 1); w.Code != http.StatusInsufficientStorage {
		t.Errorf("full on write: %d %s", w.Code, w.Body)
	}
}

// What the home answers is passed on as the files pages pass it on.
func TestChatUploadHomeErrors(t *testing.T) {
	for err, want := range map[error]int{
		files.ErrHomeStarting: http.StatusServiceUnavailable,
		files.ErrHomeBusy:     http.StatusConflict,
		files.ErrNotFound:     http.StatusConflict,
		files.ErrExists:       http.StatusConflict,
	} {
		l := &apitest.StubFilesLister{PutErr: err}
		f, _ := uploadFixture(t, l, nil)
		if w := upload(f, f.LoginAlice(), chatConv, "a.txt", "1", 1); w.Code != want {
			t.Errorf("%v: %d %s, want %d", err, w.Code, w.Body, want)
		}
	}
}

// Uploads are the person's own: an app's token is refused, and nothing is
// written while chat is off.
func TestChatUploadIsOnlyForThePerson(t *testing.T) {
	l := &apitest.StubFilesLister{}
	f, _ := uploadFixture(t, l, nil)
	_ = f.LoginAlice()
	text, _, err := f.Tokens.Create(context.Background(), model.Actor{Person: apitest.LocalAlice()}, token.Token{
		Name: "chat", Owner: apitest.LocalAlice(), Scope: token.ScopeReadWrite,
		App: &token.App{Namespace: gatewaytest.Namespace, Name: f.GetWorkspace(apitest.LocalAlice(), "chat").ObjectName(), Short: "chat"},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("PUT", "/api/chat/conversations/"+chatConv+"/uploads?name=a.txt", strings.NewReader("x"))
	r.Header.Set("Authorization", "Bearer "+text)
	r.Header.Set("Content-Type", "application/octet-stream")
	w := httptest.NewRecorder()
	f.Srv.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("an app's token: %d %s", w.Code, w.Body)
	}

	off := apitest.New(t, apitest.Options{Files: l, ChatOff: true, AppAddr: func(context.Context, workload.Ref, int32) (string, error) { return "127.0.0.1:1", nil }},
		chatTemplate(), chatApp(apitest.LocalAlice(), "chat", "Running"))
	if w := upload(off, off.LoginAlice(), chatConv, "a.txt", "x", 1); w.Code != http.StatusNotFound {
		t.Errorf("chat off: %d %s", w.Code, w.Body)
	}
	if len(l.Puts) != 0 {
		t.Errorf("puts %q", l.Puts)
	}
}

// A message's files go to pi as the list after the text that the composer
// has always sent, so a chat app started before uploads reads them too.
func TestChatMessageListsItsFiles(t *testing.T) {
	f, bridges := chatFixture(t)
	alice := bridges[apitest.LocalAlice()]
	alice.stream = "data: {\"type\":\"start\"}\n\ndata: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n"
	c := f.LoginAlice()
	path := "/api/chat/conversations/" + chatConv + "/messages"
	up := "chat-uploads/" + chatConv + "/sales.csv"
	w := f.Do("POST", path, `{"text":"Chart this","files":["`+up+`","notes/plan.md"]}`, c)
	if w.Code != http.StatusOK {
		t.Fatalf("send: %d %s", w.Code, w.Body)
	}
	alice.mu.Lock()
	got := alice.body[len(alice.body)-1]
	alice.mu.Unlock()
	var sent struct{ Text string }
	_ = json.Unmarshal([]byte(got), &sent)
	if want := "Chart this\n\nFiles in my home folder:\n- " + up + "\n- notes/plan.md"; sent.Text != want || strings.Contains(got, `"files"`) {
		t.Errorf("reached the pod as %s", got)
	}

	tooMany := `"a"` + strings.Repeat(`,"a"`, 20)
	for _, files := range []string{tooMany, `"../x"`, `"/etc/passwd"`, `"a/../b"`, `""`, `"a\nb"`, `"."`} {
		if w := f.Do("POST", path, `{"text":"hi","files":[`+files+`]}`, c); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("files %.40s: %d %s", files, w.Code, w.Body)
		}
	}
	if n := len(alice.requests()); n != 1 {
		t.Errorf("refused messages reached the pod: %d requests", n)
	}
}

// A reloaded message shows its files as files, not as the list pi reads.
func TestChatHistoryShowsAMessagesFiles(t *testing.T) {
	f, bridges := chatFixture(t)
	up := "chat-uploads/" + chatConv + "/Q3 sales.csv"
	bridges[apitest.LocalAlice()].history = `{"id":"` + chatConv + `","messages":[
		{"id":"m1","role":"user","parts":[{"type":"text","text":"Chart this\n\nFiles in my home folder:\n- ` + up + `\n- notes.md"}]},
		{"id":"m2","role":"assistant","parts":[{"type":"text","text":"Done.\n\nFiles in my home folder:\n- x.md","state":"done"},{"type":"file","url":"https://evil.example/x","mediaType":"text/html"}]},
		{"id":"m3","role":"user","parts":[{"type":"text","text":"Files in my home folder:\n- not a list\nmore"}]}]}`
	w := f.Do("GET", "/api/chat/conversations/"+chatConv, "", f.LoginAlice())
	if w.Code != http.StatusOK {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	var h struct {
		Messages []struct {
			Parts []map[string]any
		}
	}
	_ = json.Unmarshal(w.Body.Bytes(), &h)
	if len(h.Messages) != 3 {
		t.Fatalf("history %s", w.Body)
	}
	want := []map[string]any{
		{"type": "text", "text": "Chart this"},
		{"type": "file", "filename": "Q3 sales.csv", "mediaType": "text/csv", "url": "/api/files/raw?path=" + url.QueryEscape(up)},
		{"type": "file", "filename": "notes.md", "mediaType": "text/markdown", "url": "/api/files/raw?path=notes.md"},
	}
	if got, _ := json.Marshal(h.Messages[0].Parts); string(got) != mustJSON(want) {
		t.Errorf("user message parts %s", got)
	}
	// Pi's own text is pi's, and a file part pi's pod sends is left out.
	if parts := h.Messages[1].Parts; len(parts) != 1 || parts[0]["type"] != "text" || !strings.Contains(parts[0]["text"].(string), "x.md") {
		t.Errorf("assistant parts %v", parts)
	}
	if parts := h.Messages[2].Parts; len(parts) != 1 || parts[0]["type"] != "text" {
		t.Errorf("a list that is not one is text: %v", parts)
	}
}

// Deleting a conversation deletes its uploads from the caller's own home.
func TestChatDeleteRemovesItsUploads(t *testing.T) {
	l := &apitest.StubFilesLister{}
	f, _ := uploadFixture(t, l, nil)
	if w := f.Do("DELETE", "/api/chat/conversations/"+chatConv, "", f.LoginAlice()); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	want := apitest.LocalAlice() + ":chat-uploads/" + chatConv
	waitUntil(t, func() bool {
		l.Mu.Lock()
		defer l.Mu.Unlock()
		return len(l.Removed) == 1 && l.Removed[0] == want
	})
}

// The files of Slack messages still to be saved for it go too.
func TestChatDeleteForgetsItsSlackFiles(t *testing.T) {
	f, _ := uploadFixture(t, &apitest.StubFilesLister{}, nil)
	rows, now, ctx := f.Db.SlackFiles(), time.Now(), context.Background()
	const other = "aaaaaaaa-0000-4000-8000-000000000009"
	for _, id := range []string{chatConv, other} {
		if err := rows.Keep(ctx, store.SlackFile{Conversation: id, File: "F0001", Person: apitest.LocalAlice(), Channel: "D0001", Expires: now.Add(time.Hour)}, now); err != nil {
			t.Fatal(err)
		}
	}
	if w := f.Do("DELETE", "/api/chat/conversations/"+chatConv, "", f.LoginAlice()); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	for id, want := range map[string]int{chatConv: 0, other: 1} {
		if got, err := rows.In(ctx, apitest.LocalAlice(), id, now); err != nil || len(got) != want {
			t.Errorf("%s: %+v, %v, want %d", id, got, err, want)
		}
	}
}

// A home that is busy when the conversation is deleted (a restore or a move
// holds it) is tried again, as one that is starting is: the uploads still go.
func TestChatDeleteTriesABusyHomeAgain(t *testing.T) {
	l := &apitest.StubFilesLister{RemoveErrs: []error{files.ErrHomeBusy}}
	f, _ := uploadFixture(t, l, nil)
	if w := f.Do("DELETE", "/api/chat/conversations/"+chatConv, "", f.LoginAlice()); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	want := apitest.LocalAlice() + ":chat-uploads/" + chatConv
	for range 500 {
		l.Mu.Lock()
		got := slices.Clone(l.Removed)
		l.Mu.Unlock()
		if len(got) == 2 && got[1] == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the uploads were not deleted after the home was free")
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// An upload is audited by conversation, not by the file or its folder.
func TestChatUploadAuditRowCarriesNoPath(t *testing.T) {
	const marker = "marker-4711"
	tests := []struct {
		name, file string
	}{
		{"marker in the file name", marker + ".csv"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := uploadFixture(t, &apitest.StubFilesLister{}, nil)
			if w := upload(f, f.LoginAlice(), chatConv, tt.file, "a,b\n", 4); w.Code != http.StatusCreated {
				t.Fatalf("upload: %d %s", w.Code, w.Body)
			}
			evs, err := f.Db.Audit().List(context.Background(), 50)
			if err != nil {
				t.Fatal(err)
			}
			var got []store.AuditEvent
			for _, e := range evs {
				if e.Action == "file.upload" {
					got = append(got, e)
				}
			}
			if len(got) != 1 {
				t.Fatalf("audit = %+v", evs)
			}
			e := got[0]
			if e.ObjectName != "" || e.ObjectID != chatConv || string(e.Detail) != `{"bytes":4}` {
				t.Errorf("row = %+v %s", e, e.Detail)
			}
			if row := fmt.Sprintf("%+v %s", e, e.Detail); strings.Contains(row, marker) || strings.Contains(row, "chat-uploads") {
				t.Errorf("the row holds a path: %s", row)
			}
		})
	}
}
