package framesmcp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nebari-dev/javo/internal/frames"
)

// Every failed Frames call must leave a WARN line for operators. The 401 path
// logs frames.token_refused separately; token-source failures get their own
// message so they are not mistaken for Frames being down.
func TestFailureLogs(t *testing.T) {
	const timeout = 200 * time.Millisecond
	tests := []struct {
		name   string
		base   string
		frames func(*fakeFrames)
		tokens frames.TokenSource
		want   []string
	}{
		{
			name: "token source failure",
			tokens: tokenFunc(func(context.Context) (string, error) {
				return "", errors.New("mint failed")
			}),
			want: []string{"frames.token_failed", "list_frames"},
		},
		{
			name: "invalid URL",
			base: "http://[::1",
			want: []string{"frames.call_failed", "list_frames", "http://[::1"},
		},
		{
			name: "Frames down",
			base: "http://127.0.0.1:1",
			want: []string{"frames.call_failed", "list_frames", "http://127.0.0.1:1"},
		},
		{
			name:   "Frames 5xx",
			frames: func(f *fakeFrames) { f.status = http.StatusInternalServerError },
			want:   []string{"frames.call_failed", "list_frames"},
		},
		{
			name:   "Frames times out",
			frames: func(f *fakeFrames) { f.stallCall = true },
			want:   []string{"frames.call_failed", "list_frames"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			fake := newFakeFrames(t, tt.frames)
			base := tt.base
			if base == "" {
				base = fake.URL
			}
			tokens := tt.tokens
			if tokens == nil {
				tokens = tokenFunc(giveSecret)
			}
			cs := agent(t, NewHandler(Config{URL: base, Timeout: timeout, Tokens: tokens, Version: "test"}))
			res, err := cs.CallTool(context.Background(), &sdk.CallToolParams{Name: "list_frames"})
			if err != nil {
				t.Fatalf("CallTool: %v", err)
			}
			if !res.IsError {
				t.Fatal("a failed Frames call did not come back as a tool error")
			}
			out := logs.String()
			for _, w := range tt.want {
				if !strings.Contains(out, w) {
					t.Errorf("log lacks %q:\n%s", w, out)
				}
			}
			if strings.Contains(out, secret) || strings.Contains(out, fakeBody) {
				t.Errorf("a log line carries the token or Frames' answer body:\n%s", out)
			}
		})
	}
}
