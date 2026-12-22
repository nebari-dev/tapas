package telemetry_test

import (
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/protobuf/proto"

	"github.com/nebari-dev/javo/internal/audit"
	"github.com/nebari-dev/javo/internal/telemetry"
)

// received is one request the OTLP receiver got.
type received struct {
	method, path string
	header       http.Header
	body         []byte
	req          *collogspb.ExportLogsServiceRequest
}

// receiver is an OTLP/HTTP logs receiver that decodes every request and
// answers as answer says.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	got    []received
	answer func(w http.ResponseWriter)
}

func newReceiver(t *testing.T, answer func(w http.ResponseWriter)) *receiver {
	t.Helper()
	rc := &receiver{answer: answer}
	rc.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading the request: %v", err)
		}
		var req collogspb.ExportLogsServiceRequest
		if err := proto.Unmarshal(body, &req); err != nil {
			t.Errorf("the request is not an ExportLogsServiceRequest: %v", err)
		}
		rc.mu.Lock()
		rc.got = append(rc.got, received{r.Method, r.URL.RequestURI(), r.Header.Clone(), body, &req})
		rc.mu.Unlock()
		if rc.answer != nil {
			rc.answer(w)
		}
	}))
	t.Cleanup(rc.Close)
	return rc
}

func (rc *receiver) requests() []received {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]received(nil), rc.got...)
}

// partial answers 200 with an OTLP response that carries a partial success.
func partial(rejected int64, msg string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		b, err := proto.Marshal(&collogspb.ExportLogsServiceResponse{
			PartialSuccess: &collogspb.ExportLogsPartialSuccess{RejectedLogRecords: rejected, ErrorMessage: msg},
		})
		if err != nil {
			panic(err)
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		_, _ = w.Write(b)
	}
}

// status answers code with body.
func status(code int, body string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

func i64(n int64) *int64 { return &n }

var sendTime = time.Date(2026, 12, 16, 9, 30, 0, 123456789, time.UTC)

// fullEvent sets every field, app included, which is never sent.
func fullEvent() audit.Event {
	return audit.Event{
		Version: 1, ID: "0197a3c1", Time: sendTime, App: "tapas",
		Action: "connector.call", Result: audit.ResultRefused, Outcome: "denied_policy",
		Operation: "notion-search", Count: i64(3), Bytes: i64(0),
		ActorKind: "system", ActorComponent: "cli", ActorSubject: "subj-1",
		ViaKind: "token", ViaTokenID: "tok-1",
		ObjectKind: "connector", ObjectID: "obj-1", ObjectOwner: "owner-1",
		SourceIP: "10.0.0.1",
	}
}

// attrs is a record's attributes as key to value: a string, or an int64.
func attrs(t *testing.T, kvs []*commonpb.KeyValue) map[string]any {
	t.Helper()
	out := map[string]any{}
	for _, kv := range kvs {
		if _, ok := out[kv.Key]; ok {
			t.Errorf("attribute %q is given twice", kv.Key)
		}
		switch v := kv.Value.GetValue().(type) {
		case *commonpb.AnyValue_StringValue:
			out[kv.Key] = v.StringValue
		case *commonpb.AnyValue_IntValue:
			out[kv.Key] = v.IntValue
		default:
			t.Errorf("attribute %q is %T, want a string or an int", kv.Key, v)
		}
	}
	return out
}

func TestAuditSenderWire(t *testing.T) {
	tests := []struct {
		name  string
		event audit.Event
		want  map[string]any
	}{
		{
			name:  "every field",
			event: fullEvent(),
			want: map[string]any{
				"audit.audit_version": int64(1), "audit.id": "0197a3c1",
				"audit.action": "connector.call", "audit.result": "refused", "audit.outcome": "denied_policy",
				"audit.operation": "notion-search", "audit.count": int64(3), "audit.bytes": int64(0),
				"audit.actor.kind": "system", "audit.actor.component": "cli", "audit.actor.subject": "subj-1",
				"audit.via.kind": "token", "audit.via.token_id": "tok-1",
				"audit.object.kind": "connector", "audit.object.id": "obj-1", "audit.object.owner_subject": "owner-1",
				"audit.source_ip": "10.0.0.1",
			},
		},
		{
			name: "absent fields are left out",
			event: audit.Event{
				Version: 1, ID: "0197a3c2", Time: sendTime, Action: "app.create", Result: audit.ResultAllowed,
				ActorKind: "person", ViaKind: "session", ObjectKind: "app",
			},
			want: map[string]any{
				"audit.audit_version": int64(1), "audit.id": "0197a3c2", "audit.action": "app.create",
				"audit.result": "allowed", "audit.actor.kind": "person", "audit.via.kind": "session",
				"audit.object.kind": "app",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rc := newReceiver(t, nil)
			s, err := telemetry.NewAuditSender(rc.URL + "/v1/logs")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Send(context.Background(), []audit.Event{tc.event}); err != nil {
				t.Fatalf("Send: %v", err)
			}
			got := rc.requests()
			if len(got) != 1 {
				t.Fatalf("the receiver got %d requests, want 1", len(got))
			}
			r := got[0]
			if r.method != http.MethodPost || r.path != "/v1/logs" {
				t.Errorf("request is %s %s, want POST /v1/logs", r.method, r.path)
			}
			if ct := r.header.Get("Content-Type"); ct != "application/x-protobuf" {
				t.Errorf("Content-Type is %q, want application/x-protobuf", ct)
			}
			rls := r.req.GetResourceLogs()
			if len(rls) != 1 || len(rls[0].GetScopeLogs()) != 1 || len(rls[0].GetScopeLogs()[0].GetLogRecords()) != 1 {
				t.Fatalf("want one resource, one scope and one record, got %v", r.req)
			}
			rec := rls[0].GetScopeLogs()[0].GetLogRecords()[0]
			if rec.GetTimeUnixNano() != uint64(sendTime.UnixNano()) {
				t.Errorf("timeUnixNano is %d, want %d", rec.GetTimeUnixNano(), sendTime.UnixNano())
			}
			if rec.GetBody() != nil {
				t.Errorf("the body is %v, want none", rec.GetBody())
			}
			a := attrs(t, rec.GetAttributes())
			if len(a) != len(tc.want) {
				t.Errorf("attributes are %v, want %v", a, tc.want)
			}
			for k, v := range tc.want {
				if a[k] != v {
					t.Errorf("attribute %q is %#v, want %#v", k, a[k], v)
				}
			}
			if _, ok := a["audit.app"]; ok {
				t.Error("audit.app is sent; the collector sets app")
			}
		})
	}
}

func TestAuditSenderSendsTheBatchInOrder(t *testing.T) {
	rc := newReceiver(t, nil)
	s, err := telemetry.NewAuditSender(rc.URL + "/v1/logs")
	if err != nil {
		t.Fatal(err)
	}
	var events []audit.Event
	for _, id := range []string{"e1", "e2", "e3"} {
		e := fullEvent()
		e.ID = id
		events = append(events, e)
	}
	if err := s.Send(context.Background(), events); err != nil {
		t.Fatal(err)
	}
	got := rc.requests()
	if len(got) != 1 {
		t.Fatalf("the receiver got %d requests, want 1", len(got))
	}
	var ids []string
	for _, rl := range got[0].req.GetResourceLogs() {
		for _, sl := range rl.GetScopeLogs() {
			for _, rec := range sl.GetLogRecords() {
				ids = append(ids, attrs(t, rec.GetAttributes())["audit.id"].(string))
			}
		}
	}
	if strings.Join(ids, ",") != "e1,e2,e3" {
		t.Errorf("records are %v, want e1,e2,e3 in one request", ids)
	}
}

// secrets are what no error text may hold: the URL's query, user info and
// host, a response body, a partial success's message and an event value.
var secrets = []string{"querysecret", "usersecret", "bodysecret", "messagesecret", "subj-1", "notion-search", "127.0.0.1"}

func checkNoSecrets(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	for _, s := range secrets {
		if strings.Contains(err.Error(), s) {
			t.Errorf("the error %q holds %q", err, s)
		}
	}
}

func TestAuditSenderAnswers(t *testing.T) {
	const refused, retry, ok = "refused", "retry", "ok"
	tests := []struct {
		name   string
		answer func(w http.ResponseWriter)
		want   string
		status int // of the SendError, for retry
	}{
		{"200 with no body", func(w http.ResponseWriter) {}, ok, 0},
		{"204", status(http.StatusNoContent, ""), ok, 0},
		{"200 with nothing rejected", partial(0, ""), ok, 0},
		{"200 with a message and nothing rejected", partial(0, "messagesecret"), ok, 0},
		{"200 with records rejected", partial(2, "messagesecret"), retry, 200},
		// Only an OTLP answer can say the records were stored: a wrong URL or
		// a proxy that answers 200 with a page must not mark events sent, so a
		// 2xx with a body that is not protobuf is sent again.
		{"200 text/html with a body", func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html>bodysecret</html>")
		}, retry, 200},
		{"200 with a body and no Content-Type", func(w http.ResponseWriter) {
			w.Header()["Content-Type"] = nil // no sniffing: the answer has none
			_, _ = io.WriteString(w, "bodysecret")
		}, retry, 200},
		// An empty 2xx says nothing was rejected, whatever its Content-Type.
		{"200 text/html with no body", func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/html")
		}, ok, 0},
		{"200 with a body that is not OTLP", func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/x-protobuf")
			_, _ = w.Write([]byte{0xff, 0xff, 0xff, 'b', 'o', 'd', 'y', 's', 'e', 'c', 'r', 'e', 't'})
		}, retry, 200},
		{"400", status(http.StatusBadRequest, "bodysecret"), refused, 0},
		{"401", status(http.StatusUnauthorized, "bodysecret"), retry, 401},
		{"404", status(http.StatusNotFound, "bodysecret"), retry, 404},
		{"413", status(http.StatusRequestEntityTooLarge, "bodysecret"), retry, 413},
		{"429", status(http.StatusTooManyRequests, "bodysecret"), retry, 429},
		{"500", status(http.StatusInternalServerError, "bodysecret"), retry, 500},
		{"502", status(http.StatusBadGateway, "bodysecret"), retry, 502},
		{"503", status(http.StatusServiceUnavailable, "bodysecret"), retry, 503},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rc := newReceiver(t, tc.answer)
			s, err := telemetry.NewAuditSender(rc.URL + "/v1/logs?k=querysecret")
			if err != nil {
				t.Fatal(err)
			}
			err = s.Send(context.Background(), []audit.Event{fullEvent()})
			checkNoSecrets(t, err)
			switch tc.want {
			case ok:
				if err != nil {
					t.Errorf("Send = %v, want nil", err)
				}
			case refused:
				if !errors.Is(err, audit.ErrRefused) {
					t.Errorf("Send = %v, want ErrRefused", err)
				}
				if _, isSend := errors.AsType[*audit.SendError](err); isSend {
					t.Errorf("Send = %v, a refusal is not a SendError", err)
				}
			case retry:
				if errors.Is(err, audit.ErrRefused) {
					t.Errorf("Send = %v, want not ErrRefused", err)
				}
				se, isSend := errors.AsType[*audit.SendError](err)
				if !isSend {
					t.Fatalf("Send = %v, want a SendError", err)
				}
				if se.Status != tc.status {
					t.Errorf("SendError status %d, want %d", se.Status, tc.status)
				}
			}
			if n := len(rc.requests()); n != 1 {
				t.Errorf("the receiver got %d requests, want 1: nothing retries behind the exporter", n)
			}
		})
	}
}

func TestAuditSenderFollowsNoRedirect(t *testing.T) {
	var hit sync.Mutex
	elsewhere := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hit.Lock()
		elsewhere++
		hit.Unlock()
	}))
	t.Cleanup(other.Close)
	for _, code := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			rc := newReceiver(t, func(w http.ResponseWriter) {
				w.Header().Set("Location", other.URL+"/v1/logs")
				w.WriteHeader(code)
			})
			s, err := telemetry.NewAuditSender(rc.URL + "/v1/logs?k=querysecret")
			if err != nil {
				t.Fatal(err)
			}
			err = s.Send(context.Background(), []audit.Event{fullEvent()})
			checkNoSecrets(t, err)
			se, isSend := errors.AsType[*audit.SendError](err)
			if !isSend || se.Status != code {
				t.Errorf("Send = %v, want a SendError with status %d", err, code)
			}
		})
	}
	hit.Lock()
	defer hit.Unlock()
	if elsewhere != 0 {
		t.Errorf("a redirect was followed %d times", elsewhere)
	}
}

func TestAuditSenderWithNoAnswer(t *testing.T) {
	// A port that was listening and is closed now.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := l.Addr().String()
	_ = l.Close()

	// A receiver that never answers.
	stuck := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stuck }))
	t.Cleanup(func() { close(stuck); slow.Close() })

	tests := []struct {
		name    string
		url     string
		timeout time.Duration
	}{
		{"closed port", "http://usersecret:pw@" + closed + "/v1/logs?k=querysecret", 0},
		{"no answer before the deadline", slow.URL + "/v1/logs?k=querysecret", 100 * time.Millisecond},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := telemetry.NewAuditSender(tc.url)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if tc.timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.timeout)
				defer cancel()
			}
			err = s.Send(ctx, []audit.Event{fullEvent()})
			checkNoSecrets(t, err)
			if errors.Is(err, audit.ErrRefused) {
				t.Errorf("Send = %v, want not ErrRefused", err)
			}
			se, isSend := errors.AsType[*audit.SendError](err)
			if !isSend || se.Status != 0 {
				t.Errorf("Send = %v, want a SendError with status 0", err)
			}
		})
	}
}

func TestAuditSenderClientSettings(t *testing.T) {
	s, err := telemetry.NewAuditSender("http://collector:4318/v1/logs")
	if err != nil {
		t.Fatal(err)
	}
	c := telemetry.AuditSenderClient(s)
	if c.Timeout != 15*time.Second {
		t.Errorf("timeout is %v, want 15s", c.Timeout)
	}
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("transport is %T, want its own *http.Transport", c.Transport)
	}
	if tr == http.DefaultTransport {
		t.Error("the sender uses http.DefaultTransport, want its own")
	}
	if c == http.DefaultClient {
		t.Error("the sender uses http.DefaultClient, want its own")
	}
}

// countingBody is an answer body of 1 MiB that counts what is read.
type countingBody struct {
	mu   sync.Mutex
	read int
}

func (b *countingBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := min(len(p), 1<<20-b.read)
	if n == 0 {
		return 0, io.EOF
	}
	for i := range n {
		p[i] = 'x'
	}
	b.read += n
	return n, nil
}

func (b *countingBody) Close() error { return nil }

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAuditSenderReadsAtMost64KiBOfAnAnswer(t *testing.T) {
	const limit = 64 << 10
	tests := []struct {
		name   string
		code   int
		ctype  string
		refuse bool
	}{
		{"2xx protobuf", http.StatusOK, "application/x-protobuf", false},
		{"400", http.StatusBadRequest, "text/plain", true},
		{"500", http.StatusInternalServerError, "text/plain", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := telemetry.NewAuditSender("http://collector:4318/v1/logs")
			if err != nil {
				t.Fatal(err)
			}
			body := &countingBody{}
			telemetry.AuditSenderClient(s).Transport = roundTripper(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: tc.code, Header: http.Header{"Content-Type": {tc.ctype}},
					Body: body, Request: r,
				}, nil
			})
			err = s.Send(context.Background(), []audit.Event{fullEvent()})
			if tc.refuse != errors.Is(err, audit.ErrRefused) {
				t.Errorf("Send = %v, refused want %v", err, tc.refuse)
			}
			if tc.code == http.StatusOK {
				// A 2xx whose answer cannot be read whole cannot say it rejected
				// nothing: it is sent again.
				if se, ok := errors.AsType[*audit.SendError](err); !ok || se.Status != http.StatusOK {
					t.Errorf("Send = %v, want a SendError with status 200", err)
				}
			}
			body.mu.Lock()
			defer body.mu.Unlock()
			// The answer is read through a limit of one byte past 64 KiB.
			if body.read > limit+1 {
				t.Errorf("read %d bytes of the answer, want at most %d", body.read, limit+1)
			}
		})
	}
}

func TestNewAuditSenderRefusesABadURL(t *testing.T) {
	tests := []struct {
		name, url string
	}{
		{"empty", ""},
		{"no scheme", "collector:4318/v1/logs"},
		{"not http", "ftp://collector/v1/logs?k=querysecret"},
		{"no host", "http:///v1/logs?k=querysecret"},
		{"does not parse", "http://usersecret@[::1/v1/logs?k=querysecret"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := telemetry.NewAuditSender(tc.url)
			if err == nil {
				t.Fatalf("NewAuditSender(%q) = %v, want an error", tc.url, s)
			}
			checkNoSecrets(t, err)
		})
	}
}

// otelVars are the variables of the OpenTelemetry exporters that could
// change where a request goes, its headers or its TLS settings (2F9).
func otelVars(t *testing.T) map[string]string {
	t.Helper()
	dir := t.TempDir()
	cert := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(cert, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT":           "http://127.0.0.1:1",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT":      "http://127.0.0.1:1/v1/logs",
		"OTEL_EXPORTER_OTLP_HEADERS":            "authorization=Bearer otelsecret",
		"OTEL_EXPORTER_OTLP_LOGS_HEADERS":       "x-tenant=otelsecret",
		"OTEL_EXPORTER_OTLP_CERTIFICATE":        cert,
		"OTEL_EXPORTER_OTLP_CLIENT_CERTIFICATE": cert,
		"OTEL_EXPORTER_OTLP_CLIENT_KEY":         cert,
		"OTEL_EXPORTER_OTLP_COMPRESSION":        "gzip",
		"OTEL_EXPORTER_OTLP_TIMEOUT":            "1",
		"OTEL_SDK_DISABLED":                     "true",
	}
}

func TestAuditSenderReadsNoOTELVariable(t *testing.T) {
	send := func(t *testing.T) received {
		t.Helper()
		rc := newReceiver(t, nil)
		s, err := telemetry.NewAuditSender(rc.URL + "/v1/logs")
		if err != nil {
			t.Fatal(err)
		}
		if tr := telemetry.AuditSenderClient(s).Transport.(*http.Transport); tr.TLSClientConfig != nil {
			t.Errorf("the transport has TLS settings %v, want the defaults", tr.TLSClientConfig)
		}
		if err := s.Send(context.Background(), []audit.Event{fullEvent()}); err != nil {
			t.Fatalf("Send: %v", err)
		}
		got := rc.requests()
		if len(got) != 1 {
			t.Fatalf("the receiver got %d requests, want 1", len(got))
		}
		return got[0]
	}
	none := send(t)
	for k, v := range otelVars(t) {
		t.Setenv(k, v)
	}
	set := send(t)
	if set.method != none.method || set.path != none.path {
		t.Errorf("with OTEL_* set the request is %s %s, want %s %s", set.method, set.path, none.method, none.path)
	}
	if !bytes.Equal(set.body, none.body) {
		t.Error("with OTEL_* set the request's body differs")
	}
	for _, h := range []http.Header{set.header, none.header} {
		h.Del("Host") // the receivers listen on different ports
	}
	if len(set.header) != len(none.header) {
		t.Errorf("with OTEL_* set the headers are %v, want %v", set.header, none.header)
	}
	for k, v := range none.header {
		if strings.Join(set.header[k], ",") != strings.Join(v, ",") {
			t.Errorf("with OTEL_* set header %s is %v, want %v", k, set.header[k], v)
		}
	}
}

func TestAuditSenderTakesNoCertificateFromOTELVariables(t *testing.T) {
	// A TLS receiver whose certificate the system does not trust: with
	// OTEL_EXPORTER_OTLP_CERTIFICATE naming it, it is still not trusted.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	pemCert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(ca, pemCert, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"OTEL_EXPORTER_OTLP_CERTIFICATE", "OTEL_EXPORTER_OTLP_LOGS_CERTIFICATE"} {
		t.Setenv(k, ca)
	}
	s, err := telemetry.NewAuditSender(srv.URL + "/v1/logs")
	if err != nil {
		t.Fatal(err)
	}
	err = s.Send(context.Background(), []audit.Event{fullEvent()})
	if se, ok := errors.AsType[*audit.SendError](err); !ok || se.Status != 0 {
		t.Errorf("Send = %v, want a SendError with status 0: the certificate is not trusted", err)
	}
}
