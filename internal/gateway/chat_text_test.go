package gateway_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
)

type uploadedText struct {
	Path, Text, TextError string
	TextTruncated         bool
}

// The chat app reads the text of an uploaded PDF, DOCX or XLSX, and the
// answer says where it saved it. Other files are not sent to it.
func TestChatUploadReadsTheTextOfDocuments(t *testing.T) {
	l := &apitest.StubFilesLister{}
	f, bridges := uploadFixture(t, l, nil)
	alice := bridges[apitest.LocalAlice()]
	c := f.LoginAlice()
	dir := "chat-uploads/" + chatConv
	w := upload(f, c, chatConv, "Q3 Report.PDF", "%PDF-1.7", 8)
	if w.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	got := apitest.Decode[uploadedText](t, w)
	if got.Path != dir+"/Q3 Report.PDF" || got.Text != dir+"/Q3 Report.PDF.md" || got.TextError != "" {
		t.Errorf("answer %+v", got)
	}
	if reqs := alice.requests(); len(reqs) != 1 || reqs[0] != "POST /v1/extract" || alice.body[0] != `{"path":"`+dir+`/Q3 Report.PDF"}` {
		t.Errorf("chat pod got %v %v", reqs, alice.body)
	}
	alice.mu.Lock()
	alice.extract = `{"text":"` + dir + `/big.xlsx.md","truncated":true}`
	alice.mu.Unlock()
	if got := apitest.Decode[uploadedText](t, upload(f, c, chatConv, "big.xlsx", "PK", 2)); !got.TextTruncated {
		t.Errorf("cut text: %+v", got)
	}
	if got := apitest.Decode[uploadedText](t, upload(f, c, chatConv, "notes.txt", "hi", 2)); got.Text != "" || got.TextError != "" {
		t.Errorf("a text file: %+v", got)
	}
	if n := len(alice.requests()); n != 2 {
		t.Errorf("chat pod got %d requests", n)
	}
}

// A document whose text is not read is still uploaded: the answer says
// why, and pi can open the file itself.
func TestChatUploadSaysWhenTheTextIsNotRead(t *testing.T) {
	l := &apitest.StubFilesLister{}
	f, bridges := uploadFixture(t, l, nil)
	alice := bridges[apitest.LocalAlice()]
	c := f.LoginAlice()
	for _, tc := range []struct {
		status int
		code   string
		says   string
	}{
		{http.StatusUnprocessableEntity, chatbridge.CodeUnreadable, "x"},
		// A chat app started before Tapas read documents.
		{http.StatusNotFound, "", reasons.Msg(reasons.MsgChatTextAppOutdated)},
		{http.StatusInternalServerError, chatbridge.CodePiFailed, reasons.Msg(reasons.MsgChatTextNotRead)},
	} {
		alice.mu.Lock()
		alice.status, alice.code = tc.status, tc.code
		alice.mu.Unlock()
		w := upload(f, c, chatConv, "scan.pdf", "%PDF", 4)
		got := apitest.Decode[uploadedText](t, w)
		if w.Code != http.StatusCreated || got.Text != "" || got.TextError != tc.says {
			t.Errorf("%d %s: %d %+v", tc.status, tc.code, w.Code, got)
		}
	}
	if len(l.Puts) != 3 {
		t.Errorf("puts %q", l.Puts)
	}
}

// Without a running chat app the document is saved, and the answer says
// its text was not read.
func TestChatUploadWithoutAChatAppSkipsTheText(t *testing.T) {
	l := &apitest.StubFilesLister{}
	f := apitest.New(t, apitest.Options{Files: l}, chatTemplate(), chatApp(apitest.LocalAlice(), "chat", "Stopped"))
	w := upload(f, f.LoginAlice(), chatConv, "plan.docx", "PK", 2)
	got := apitest.Decode[uploadedText](t, w)
	if w.Code != http.StatusCreated || got.Text != "" || !strings.Contains(got.TextError, "not read") {
		t.Fatalf("%d %+v", w.Code, got)
	}
}

// A message lists up to 20 files: ten documents, each with its text.
func TestChatMessageListsDocumentsWithTheirText(t *testing.T) {
	f, bridges := chatFixture(t)
	alice := bridges[apitest.LocalAlice()]
	alice.stream = "data: {\"type\":\"start\"}\n\ndata: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n"
	c := f.LoginAlice()
	list := func(n int) string {
		var files []string
		for i := range n {
			files = append(files, `"chat-uploads/`+chatConv+`/doc`+strconv.Itoa(i)+`.pdf"`)
		}
		return `{"text":"read these","files":[` + strings.Join(files, ",") + `]}`
	}
	path := "/api/chat/conversations/" + chatConv + "/messages"
	if w := f.Do("POST", path, list(20), c); w.Code != http.StatusOK {
		t.Errorf("20 files: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", path, list(21), c); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("21 files: %d %s", w.Code, w.Body)
	}
}
