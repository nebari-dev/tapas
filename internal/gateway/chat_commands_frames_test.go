//go:build !local

package gateway_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

// framesOn sets up a gateway whose agents reach Frames.
func framesOn(o *apitest.Options) {
	o.Frames = config.FramesCfg{Enabled: true, URL: "http://frames.invalid", Timeout: metav1.Duration{Duration: 5 * time.Second}, Service: "frames"}
	o.Mcp, o.Connectors, o.AgentTokens, o.PublicURL = true, true, &framesMinter{}, "https://tapas.example.org"
}

func TestChatFramesCommandsWhereFramesIsOn(t *testing.T) {
	tpl := chatTemplate()
	tpl.Spec.AgentFrames = true
	f, bridges := chatFixtureOpts(t, framesOn, tpl)
	alice := bridges[apitest.LocalAlice()]
	alice.commands = piCommands
	alice.stream = "data: {\"type\":\"start\"}\n\ndata: {\"type\":\"finish\"}\n\ndata: [DONE]\n\n"

	if got, want := names(listCommands(t, f)), []string{"fix-tests", "frames", "frame", "skill:review", "hello"}; !slices.Equal(got, want) {
		t.Fatalf("commands %q, want %q", got, want)
	}
	if w := f.Do("POST", "/api/chat/conversations/"+chatConv+"/messages", `{"text":"/frame Roadmap"}`, f.LoginAlice()); w.Code != http.StatusOK {
		t.Errorf("/frame: %d %s", w.Code, w.Body)
	}
}
