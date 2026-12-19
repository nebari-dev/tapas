package chat

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"
)

// endless is a stream that never ends a line.
type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

// A chat app that never ends a line must not make the gateway read it all:
// the event is refused at maxEvent and the stream is ended for the browser.
func TestRelayEndsAnEventWithNoLineFeed(t *testing.T) {
	var out bytes.Buffer
	relay(&out, io.MultiReader(strings.NewReader("data: "), endless{}), nil)
	got := out.String()
	if !strings.Contains(got, `"type":"error"`) || !strings.Contains(got, `"type":"finish"`) ||
		!strings.HasSuffix(got, "data: [DONE]\n\n") {
		t.Fatalf("relay did not end the stream: %q", got)
	}
}

// Events split across many buffer fills still arrive whole.
func TestRelayPassesALongEvent(t *testing.T) {
	long := strings.Repeat("x", 200<<10)
	in := `data: {"type":"start","messageId":"m"}` + "\n\n" +
		`data: {"type":"text-delta","id":"t","delta":"` + long + `"}` + "\n\n" +
		`data: {"type":"finish"}` + "\n\n" +
		"data: [DONE]\n\n"
	var out bytes.Buffer
	relay(&out, strings.NewReader(in), nil)
	got := out.String()
	if !strings.Contains(got, long) || strings.Contains(got, `"type":"error"`) {
		t.Fatalf("long event was not passed on whole")
	}
}

// A chat app that goes quiet (pi thinking, a long tool call) still has the
// connection kept alive with comments, so a proxy does not close it.
func TestRelayKeepsAQuietStreamAlive(t *testing.T) {
	was := keepalive
	keepalive = 10 * time.Millisecond
	t.Cleanup(func() { keepalive = was })

	pr, pw := io.Pipe()
	go func() {
		_, _ = io.WriteString(pw, `data: {"type":"start","messageId":"m"}`+"\n\n")
		time.Sleep(60 * time.Millisecond)
		_, _ = io.WriteString(pw, `data: {"type":"finish"}`+"\n\n"+"data: [DONE]\n\n")
		_ = pw.Close()
	}()
	var out bytes.Buffer
	if !relay(&out, pr, nil) {
		t.Fatalf("relay did not finish the reply: %q", out.String())
	}
	got := out.String()
	if !strings.Contains(got, ": keepalive\n\n") || !strings.HasSuffix(got, "data: [DONE]\n\n") {
		t.Fatalf("no keepalive while quiet: %q", got)
	}
}

// The gateway's own steps go on the reply's finish, beside the chat app's.
func TestRelayAddsTheGatewaysTimingToTheFinish(t *testing.T) {
	in := `data: {"type":"start","messageId":"m"}` + "\n\n" +
		`data: {"type":"finish","messageMetadata":{"model":"m1","timing":{"pi":40,"model":900}}}` + "\n\n" +
		"data: [DONE]\n\n"
	var out bytes.Buffer
	relay(&out, strings.NewReader(in), map[string]any{"app": int64(3), "chatApp": int64(55)})
	got := out.String()
	want := `"messageMetadata":{"model":"m1","timing":{"app":3,"chatApp":55,"model":900,"pi":40}}`
	if !strings.Contains(got, want) {
		t.Fatalf("finish without the gateway's timing:\n%s\nwant %s", got, want)
	}
}

// A chat app that sends no timing (one started before this change) still gets the gateway's.
func TestRelayAddsTheGatewaysTimingToAFinishWithNone(t *testing.T) {
	in := `data: {"type":"start","messageId":"m"}` + "\n\n" + `data: {"type":"finish"}` + "\n\n" + "data: [DONE]\n\n"
	var out bytes.Buffer
	relay(&out, strings.NewReader(in), map[string]any{"app": int64(3), "chatApp": int64(55)})
	if want := `{"messageMetadata":{"timing":{"app":3,"chatApp":55}},"type":"finish"}`; !strings.Contains(out.String(), want) {
		t.Fatalf("finish without the gateway's timing:\n%s\nwant %s", out.String(), want)
	}
}
