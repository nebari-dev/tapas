package chatbridge

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// pngBytes is a small PNG image.
func pngBytes(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// imageHome is a home folder with chat-uploads/c/a.png and b.png in it.
func imageHome(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	if err := os.MkdirAll(filepath.Join(h, "chat-uploads", "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a.png", "b.png"} {
		if err := os.WriteFile(filepath.Join(h, "chat-uploads", "c", n), pngBytes(t), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func imagePi(t *testing.T, home string, vision ...string) *fakePi {
	return &fakePi{t: t, sessions: t.TempDir(), reply: recordedReply(t, "stopped-reply.jsonl"), messages: getMessages(t, "reopen.jsonl"),
		models: []string{"admin/default", "fast/vision"}, vision: vision, home: home}
}

func (f *fakePi) prompted() [][]promptImage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.images)
}

// A message's images reach pi with its prompt, read from the home folder,
// on a model that takes them.
func TestImagesGoWithThePrompt(t *testing.T) {
	h := imageHome(t)
	f := imagePi(t, h, "fast/vision")
	_, srv := newBridge(t, f, nil)
	if got := send(t, srv.URL, `{"text":"what is this?","model":"fast/vision","images":["chat-uploads/c/a.png","chat-uploads/c/b.png"]}`); got != http.StatusOK {
		t.Fatalf("status %d", got)
	}
	want := base64.StdEncoding.EncodeToString(pngBytes(t))
	got := f.prompted()
	if len(got) != 1 || len(got[0]) != 2 {
		t.Fatalf("pi got %v", got)
	}
	for _, im := range got[0] {
		if im.Type != "image" || im.MimeType != "image/png" || im.Data != want {
			t.Errorf("image %+v", im)
		}
	}
	// A message without images sends pi none.
	if got := send(t, srv.URL, `{"text":"thanks"}`); got != http.StatusOK {
		t.Fatalf("status %d", got)
	}
	if got := f.prompted(); len(got) != 2 || got[1] != nil {
		t.Fatalf("pi got %v", got)
	}
}

// A model that takes text only gets no images: the message is refused, and
// the conversation is free for the next one.
func TestImagesNeedAModelThatTakesThem(t *testing.T) {
	f := imagePi(t, imageHome(t), "fast/vision")
	_, srv := newBridge(t, f, nil)
	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"what is this?","images":["chat-uploads/c/a.png"]}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || errorCode(t, resp) != CodeNoImages {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got := send(t, srv.URL, `{"text":"what is this?"}`); got != http.StatusOK {
		t.Errorf("the next message: status %d", got)
	}
}

// Only image files of the home, at most MaxImages of at most MaxImageBytes
// each, are read; pi is not asked anything for a message refused.
func TestBadImagesAreRefused(t *testing.T) {
	h := imageHome(t)
	outside := filepath.Join(t.TempDir(), "secret.png")
	if err := os.WriteFile(outside, pngBytes(t), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h, "chat-uploads", "c")
	if err := os.Symlink(outside, filepath.Join(dir, "link.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.png"), []byte("just text"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "huge.png"), append(pngBytes(t), make([]byte, MaxImageBytes)...), 0o644); err != nil {
		t.Fatal(err)
	}
	f := imagePi(t, h, "admin/default")
	_, srv := newBridge(t, f, nil)
	five := `"chat-uploads/c/a.png","chat-uploads/c/a.png","chat-uploads/c/a.png","chat-uploads/c/a.png","chat-uploads/c/a.png"`
	for images, want := range map[string]struct {
		status int
		code   string
	}{
		five:                          {http.StatusBadRequest, CodeBadRequest},
		`"chat-uploads/c/none.png"`:   {http.StatusBadRequest, CodeImageInvalid},
		`"chat-uploads/c"`:            {http.StatusBadRequest, CodeImageInvalid},
		`"../secret.png"`:             {http.StatusBadRequest, CodeImageInvalid},
		`"` + outside + `"`:           {http.StatusBadRequest, CodeImageInvalid},
		`"chat-uploads/c/link.png"`:   {http.StatusBadRequest, CodeImageInvalid},
		`"chat-uploads/c/notes.png"`:  {http.StatusBadRequest, CodeImageInvalid},
		`"chat-uploads/c/huge.png"`:   {http.StatusRequestEntityTooLarge, CodeImageTooLarge},
		`"chat-uploads/c/a.png",""`:   {http.StatusBadRequest, CodeImageInvalid},
		`"chat-uploads/c/a.png",null`: {http.StatusBadRequest, CodeImageInvalid},
	} {
		resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages", `{"text":"look","images":[`+images+`]}`)
		code := errorCode(t, resp)
		resp.Body.Close()
		if resp.StatusCode != want.status || code != want.code {
			t.Errorf("%s: %d %s, want %d %s", images, resp.StatusCode, code, want.status, want.code)
		}
	}
	if got := f.prompted(); len(got) != 0 {
		t.Fatalf("pi was prompted: %v", got)
	}
}

// Images are refused when the conversation and them would not fit in the
// request the model gets (requestCap). Without a cap there is no check.
func TestImagesMustFitTheRequest(t *testing.T) {
	f := imagePi(t, imageHome(t), "admin/default")
	_, srv := newBridge(t, f, nil)
	history, _ := json.Marshal(map[string]any{"messages": f.messages})
	tight := int64(len(history)) + requestHeadroom + 10
	resp := post(t, srv.URL+"/v1/conversations/"+convID+"/messages",
		`{"text":"look","images":["chat-uploads/c/a.png"],"requestCap":`+itoa(tight)+`}`)
	code := errorCode(t, resp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge || code != CodeImagesNoRoom {
		t.Fatalf("status %d %s", resp.StatusCode, code)
	}
	if got := send(t, srv.URL, `{"text":"look","images":["chat-uploads/c/a.png"],"requestCap":`+itoa(tight+1<<20)+`}`); got != http.StatusOK {
		t.Fatalf("with room: status %d", got)
	}
	if got := send(t, srv.URL, `{"text":"look","images":["chat-uploads/c/a.png"]}`); got != http.StatusOK {
		t.Fatalf("no cap: status %d", got)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// History carries no image's data: pi's notes about a prompt's images are
// left out of its text, and a tool's image output keeps only its type.
func TestHistoryLeavesImagesOut(t *testing.T) {
	msgs := []json.RawMessage{
		json.RawMessage(`{"role":"user","content":[{"type":"text","text":"what is this?\n\nFiles in my home folder:\n- chat-uploads/c/a.png\n\n[Image: original 4000x3000, displayed at 1568x1176. Multiply coordinates by 2.55 to map to original image.]\n[Image omitted: could not be resized below the inline image size limit.]"},{"type":"image","data":"AAAA","mimeType":"image/png"}]}`),
		json.RawMessage(`{"role":"assistant","content":[{"type":"toolCall","id":"t1","name":"read","arguments":{"path":"a.png"}}]}`),
		json.RawMessage(`{"role":"toolResult","toolCallId":"t1","toolName":"read","content":[{"type":"text","text":"Read image file [image/png]"},{"type":"image","data":"AAAA","mimeType":"image/png"}]}`),
		json.RawMessage(`{"role":"user","content":[{"type":"text","text":"[Image: my own words]"}]}`),
	}
	out := Messages(msgs)
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "AAAA") {
		t.Fatalf("history carries image data: %s", b)
	}
	if got := textOf(out[0]); got != "what is this?\n\nFiles in my home folder:\n- chat-uploads/c/a.png" {
		t.Errorf("text %q", got)
	}
	if !strings.Contains(string(b), `{"mimeType":"image/png","type":"image"}`) {
		t.Errorf("the tool's image is gone: %s", b)
	}
	// A message that is only such a line is the person's own.
	if got := textOf(out[2]); got != "[Image: my own words]" {
		t.Errorf("text %q", got)
	}
}

// The stream carries no image's data either.
func TestToolOutputLeavesImageDataOut(t *testing.T) {
	b, err := json.Marshal(toolOutput{Content: json.RawMessage(`[{"type":"text","text":"Read image file"},{"type":"image","data":"AAAA","mimeType":"image/jpeg"}]`)})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"content":[{"type":"text","text":"Read image file"},{"mimeType":"image/jpeg","type":"image"}]}`; string(b) != want {
		t.Fatalf("output %s, want %s", b, want)
	}
	b, _ = json.Marshal(toolOutput{Content: json.RawMessage(`"plain"`)})
	if string(b) != `{"content":"plain"}` {
		t.Fatalf("output %s", b)
	}
}
