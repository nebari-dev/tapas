package gateway_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/ai/agentproxy"
	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/reasons"
)

// A message's images reach the chat app by path with the most one request
// to the model may be; the files still go in the text, which a chat app
// older than images reads.
func TestChatMessageSendsItsImages(t *testing.T) {
	f, bridges := chatFixtureOpts(t, func(o *apitest.Options) {
		o.AgentModel = &agentproxy.Proxy{MaxRequestBytes: 3 << 20}
	})
	alice := bridges[apitest.LocalAlice()]
	alice.stream = "data: {\"type\":\"start\"}\n\ndata: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n"
	c := f.LoginAlice()
	path := "/api/chat/conversations/" + chatConv + "/messages"
	shot := "chat-uploads/" + chatConv + "/Screen Shot.PNG"
	w := f.Do("POST", path, `{"text":"What is wrong here?","files":["`+shot+`","notes.md"],"images":["`+shot+`"]}`, c)
	if w.Code != http.StatusOK {
		t.Fatalf("send: %d %s", w.Code, w.Body)
	}
	alice.mu.Lock()
	got := alice.body[len(alice.body)-1]
	alice.mu.Unlock()
	var sent chatbridge.SendBody
	_ = json.Unmarshal([]byte(got), &sent)
	if sent.Text != "What is wrong here?\n\nFiles in my home folder:\n- "+shot+"\n- notes.md" ||
		len(sent.Images) != 1 || sent.Images[0] != shot || sent.RequestCap != 3<<20 {
		t.Errorf("reached the pod as %s", got)
	}

	for _, body := range []string{
		// An image must be one of the message's files, and an image by its name.
		`{"text":"hi","files":["a.png"],"images":["b.png"]}`,
		`{"text":"hi","files":["notes.md"],"images":["notes.md"]}`,
		`{"text":"hi","images":["a.png"]}`,
		`{"text":"hi","files":["a.png","b.png","c.png","d.png","e.png"],"images":["a.png","b.png","c.png","d.png","e.png"]}`,
	} {
		if w := f.Do("POST", path, body, c); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if n := len(alice.requests()); n != 1 {
		t.Errorf("refused messages reached the pod: %d requests", n)
	}
}

// What the chat app says of a message's images is told in the person's
// words.
func TestChatImageRefusals(t *testing.T) {
	f, bridges := chatFixture(t)
	alice := bridges[apitest.LocalAlice()]
	c := f.LoginAlice()
	path := "/api/chat/conversations/" + chatConv + "/messages"
	for code, want := range map[string]struct {
		status int
		says   string
	}{
		chatbridge.CodeNoImages:      {http.StatusConflict, string(reasons.MsgChatNoImages)},
		chatbridge.CodeImageTooLarge: {http.StatusRequestEntityTooLarge, string(reasons.MsgChatImageTooLarge)},
		chatbridge.CodeImagesNoRoom:  {http.StatusRequestEntityTooLarge, string(reasons.MsgChatImagesNoRoom)},
		chatbridge.CodeImageInvalid:  {http.StatusUnprocessableEntity, `"location":"body.images"`},
	} {
		alice.mu.Lock()
		alice.status, alice.code = http.StatusBadRequest, code
		alice.mu.Unlock()
		w := f.Do("POST", path, `{"text":"look","files":["a.png"],"images":["a.png"]}`, c)
		if w.Code != want.status || !strings.Contains(w.Body.String(), want.says) {
			t.Errorf("%s: %d %s", code, w.Code, w.Body)
		}
	}
}
