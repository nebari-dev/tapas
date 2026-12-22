package telemetry

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"

	"github.com/nebari-dev/javo/internal/audit"
)

const (
	// auditSendTimeout bounds one send, the answer included.
	auditSendTimeout = 15 * time.Second
	// auditAnswerLimit is the most of an answer's body that is read.
	auditAnswerLimit = 64 << 10
)

// errAuditURL names no part of the URL, which may hold a secret.
var errAuditURL = errors.New("telemetry: audit export url is not http or https with a host")

// AuditSender posts audit events to the audit collector as one OTLP/HTTP
// logs request a send. It builds the request itself and has an HTTP client
// of its own, so it sees the answer's status and nothing retries behind
// the exporter. It reads no OTEL_* variable: the address is Tapas's own
// config, and the only variables it reads are the standard proxy ones.
type AuditSender struct {
	url    string
	client *http.Client
}

// NewAuditSender returns a sender that posts to url, the full address of
// Tapas's receiver on the audit collector. The error never holds the URL.
func NewAuditSender(rawURL string) (*AuditSender, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		// url.Parse's error quotes the URL, so it is not wrapped.
		return nil, errAuditURL
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &AuditSender{
		url: rawURL,
		client: &http.Client{
			Transport: transport,
			Timeout:   auditSendTimeout,
			// A redirect is an answer: its status is the send's.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Send posts events as one request, in order. It answers nil on a 2xx with
// an empty body or an OTLP answer that rejects no record; an error wrapping
// audit.ErrRefused on a 400; and an error wrapping an *audit.SendError for
// anything else: another status, a 2xx that rejects records, whose body is
// not protobuf or whose answer cannot be read, or no answer (status 0). No
// error holds the URL, an answer's body or an event value.
func (s *AuditSender) Send(ctx context.Context, events []audit.Event) error {
	body, err := proto.Marshal(exportRequest(events))
	if err != nil {
		// Validate leaves nothing proto cannot encode. Its error is not
		// wrapped: it is not one of the answers the exporter knows.
		return fmt.Errorf("telemetry: audit send: encode: %w", &audit.SendError{})
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("telemetry: audit send: %w", &audit.SendError{})
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	resp, err := s.client.Do(req)
	if err != nil {
		// The *url.Error quotes the URL, so it is not wrapped.
		return fmt.Errorf("telemetry: audit send: %w", &audit.SendError{})
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, auditAnswerLimit+1))
	switch {
	case resp.StatusCode == http.StatusBadRequest:
		return fmt.Errorf("telemetry: audit send: %w", audit.ErrRefused)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return fmt.Errorf("telemetry: audit send: %w", &audit.SendError{Status: resp.StatusCode})
	case err != nil || len(answer) > auditAnswerLimit || rejects(resp.Header.Get("Content-Type"), answer):
		// A 2xx that rejects records, or that cannot be read to say it
		// rejects none, is sent again.
		return fmt.Errorf("telemetry: audit send: %w", &audit.SendError{Status: resp.StatusCode})
	}
	return nil
}

// rejects says whether a 2xx's answer fails to say every record was
// stored: it reports rejected records, does not decode, or is a body that
// is not protobuf. Only an OTLP answer can say the records were stored, so
// a wrong URL or a proxy answering 200 with a page does not mark events
// sent. An empty body, and a message with no record rejected, are a success.
func rejects(contentType string, answer []byte) bool {
	if len(answer) == 0 {
		return false
	}
	if mt, _, err := mime.ParseMediaType(contentType); err != nil || mt != "application/x-protobuf" {
		return true
	}
	var r collogspb.ExportLogsServiceResponse
	if err := proto.Unmarshal(answer, &r); err != nil {
		return true
	}
	return r.GetPartialSuccess().GetRejectedLogRecords() > 0
}

// exportRequest is events as OTLP log records, one each: the timestamp is
// the event's time and each field present is an attribute named "audit."
// and the field. app is never sent: the collector sets it. The body is
// empty: the collector writes it.
func exportRequest(events []audit.Event) *collogspb.ExportLogsServiceRequest {
	records := make([]*logspb.LogRecord, len(events))
	for i, e := range events {
		records[i] = &logspb.LogRecord{
			TimeUnixNano: uint64(e.Time.UnixNano()), // Validate keeps it after 1970
			Attributes:   eventAttributes(e),
		}
	}
	return &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{{
			ScopeLogs: []*logspb.ScopeLogs{{LogRecords: records}},
		}},
	}
}

// eventAttributes are an event's fields in the format's order, leaving out
// one that is absent.
func eventAttributes(e audit.Event) []*commonpb.KeyValue {
	kvs := make([]*commonpb.KeyValue, 0, 17)
	str := func(key, v string) {
		if v != "" {
			kvs = append(kvs, &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}})
		}
	}
	num := func(key string, v *int64) {
		if v != nil {
			kvs = append(kvs, &commonpb.KeyValue{Key: key, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: *v}}})
		}
	}
	version := int64(e.Version)
	num("audit.audit_version", &version)
	str("audit.id", e.ID)
	str("audit.action", e.Action)
	str("audit.result", e.Result)
	str("audit.outcome", e.Outcome)
	str("audit.operation", e.Operation)
	num("audit.count", e.Count)
	num("audit.bytes", e.Bytes)
	str("audit.actor.kind", e.ActorKind)
	str("audit.actor.component", e.ActorComponent)
	str("audit.actor.subject", e.ActorSubject)
	str("audit.via.kind", e.ViaKind)
	str("audit.via.token_id", e.ViaTokenID)
	str("audit.object.kind", e.ObjectKind)
	str("audit.object.id", e.ObjectID)
	str("audit.object.owner_subject", e.ObjectOwner)
	str("audit.source_ip", e.SourceIP)
	return kvs
}
