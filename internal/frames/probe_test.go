package frames_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/frames"
)

func captureLogs(t *testing.T) *bytes.Buffer {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// The start probe posts an MCP initialize without a token. A 401 with a Bearer
// challenge means Frames is there and wants a token: ready. Anything else, or
// no answer, is unreachable, with the status or error and never a body.
func TestProbeLogsWhetherFramesAnswers(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		challenge string
		body      string
		suffix    string // appended to the server URL
		wantErr   bool
		want      []string
		notWant   []string
	}{
		{name: "401 with a Bearer challenge is ready", status: 401, challenge: `Bearer resource_metadata="x"`,
			want: []string{"frames.ready", "level=INFO"}},
		{name: "a trailing slash in the url is joined once", status: 401, challenge: "Bearer", suffix: "/",
			want: []string{"frames.ready"}},
		{name: "401 without a challenge is unreachable", status: 401, wantErr: true,
			want: []string{"frames.unreachable", "level=WARN", "status=401"}},
		{name: "401 with another challenge is unreachable", status: 401, challenge: `Basic realm="x"`, wantErr: true,
			want: []string{"frames.unreachable", "status=401"}},
		{name: "404 is unreachable", status: 404, body: "SECRET-BODY", wantErr: true,
			want: []string{"frames.unreachable", "status=404"}, notWant: []string{"SECRET-BODY"}},
		{name: "200 is unreachable", status: 200, wantErr: true,
			want: []string{"frames.unreachable", "status=200"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			var method, path, auth string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				method, path, auth = r.Method, r.URL.Path, r.Header.Get("Authorization")
				_, _ = io.Copy(io.Discard, r.Body)
				if tt.challenge != "" {
					w.Header().Set("WWW-Authenticate", tt.challenge)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			err := frames.Probe(context.Background(), srv.URL+tt.suffix, srv.Client())

			if (err != nil) != tt.wantErr {
				t.Fatalf("Probe error = %v, wantErr %v", err, tt.wantErr)
			}
			if method != http.MethodPost || path != "/mcp" {
				t.Errorf("asked %s %s, want POST /mcp", method, path)
			}
			if auth != "" {
				t.Errorf("probe sent Authorization %q, want none", auth)
			}
			out := logs.String()
			for _, w := range tt.want {
				if !strings.Contains(out, w) {
					t.Errorf("log %q lacks %q", out, w)
				}
			}
			for _, w := range tt.notWant {
				if strings.Contains(out, w) || (err != nil && strings.Contains(err.Error(), w)) {
					t.Errorf("log or error carries %q", w)
				}
			}
		})
	}
}

func TestProbeClosedPortIsUnreachable(t *testing.T) {
	logs := captureLogs(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()

	err := frames.Probe(context.Background(), url, &http.Client{})

	if err == nil {
		t.Fatal("Probe error = nil, want the dial error")
	}
	if out := logs.String(); !strings.Contains(out, "frames.unreachable") || !strings.Contains(out, "err=") {
		t.Errorf("log %q lacks frames.unreachable with err", out)
	}
}
