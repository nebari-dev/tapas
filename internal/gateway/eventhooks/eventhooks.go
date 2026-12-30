// Package eventhooks receives events at an installed workflow copy's signed
// web address and hands each to store.Events.Deliver, which starts the run.
package eventhooks

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// Route is where events are delivered: the random id SetHook made, so the
// path names neither owner nor copy.
const Route = "/hooks/events/{hook}"

// Path is the address of hook id, relative to the platform's UI host.
func Path(id string) string { return "/hooks/events/" + id }

// The headers a delivery carries. The signature is "sha256=" and the hex
// HMAC-SHA256, keyed with the address's secret, of the id, ".", the
// timestamp, "." and the raw body.
const (
	HeaderID        = "X-Event-Id"
	HeaderTimestamp = "X-Event-Timestamp"
	HeaderSignature = "X-Event-Signature"
)

// Window is how far a delivery's timestamp (Unix seconds) may be from the
// receiver's clock, either way: an older delivery is not taken, so one
// copied off the wire cannot be sent again later. Within it, the same id
// starts no second run.
const Window = 5 * time.Minute

// MaxBody is the largest event read (64 KiB).
const MaxBody = 64 << 10

// limit bounds deliveries per client address (an IPv6 client by its /64),
// before any database work: a sender delivers in bursts, a scan of
// addresses spends its own bucket. limitAll bounds them across all
// clients, so many clients cannot make unbounded lookups or limiter
// entries.
var (
	limit    = ratelimit.Spec{Every: 500 * time.Millisecond, Burst: 60}
	limitAll = ratelimit.Spec{Every: 10 * time.Millisecond, Burst: 200}
)

// Receiver takes events at copies' addresses. It sits outside /api, so no
// session, origin or token check applies: the signature is the credential.
// An address that does not exist, one that waits for its owner, a missing,
// stale or wrong signature all get one answer, so a caller learns nothing
// about which addresses exist.
type Receiver struct {
	DB      *store.Store
	Trusted []netip.Prefix
	Limiter *ratelimit.Buckets
	Limit   store.EventLimit
	Now     func() time.Time
}

// ServeHTTP checks one delivery's rate, size, time and signature, and
// delivers it.
func (h *Receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hookID := r.PathValue("hook")
	if !store.IsHookID(hookID) {
		notFound(w)
		return
	}
	key := ratelimit.AddrKey(ratelimit.ClientIP(r, h.Trusted))
	if ratelimit.SharedPeer(r, h.Trusted) {
		key = "event:" + hookID
	}
	if wait, ok := h.Limiter.Take(ratelimit.Bucket{Key: key, Spec: limit}, ratelimit.Bucket{Key: "events", Spec: limitAll}); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		problem.Write(w, http.StatusTooManyRequests, reasons.Msg(reasons.MsgWebhookRateLimited))
		return
	}
	if r.ContentLength > MaxBody {
		problem.Write(w, http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgEventTooLarge))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		problem.Write(w, http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgEventTooLarge))
		return
	case err != nil:
		notFound(w)
		return
	}
	jobID, id, at, ok := h.signed(r, hookID, body)
	if !ok {
		notFound(w)
		return
	}
	if strings.Contains(id, ".") { // the signed id.time.body would split more than one way
		problem.Write(w, http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgEventInvalid, "the event id may not contain a dot"))
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		problem.Write(w, http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgEventInvalid, "the body must be a JSON object"))
		return
	}
	ev := model.WorkflowEvent{Source: model.EventSourceAddress, ID: id, At: at, Fields: fields}
	_, err = h.DB.Events().Deliver(r.Context(), jobID, ev, h.Limit)
	var invalid *model.ValidationError
	switch {
	case err == nil:
		w.WriteHeader(http.StatusAccepted)
	case errors.Is(err, store.ErrNotFound): // removed, replaced, or the copy deleted or moved meanwhile
		notFound(w)
	case errors.Is(err, store.ErrLimit):
		w.Header().Set("Retry-After", strconv.Itoa(int(h.Limit.Per.Seconds())))
		problem.Write(w, http.StatusTooManyRequests, reasons.Msg(reasons.MsgEventsTooOften))
	case errors.As(err, &invalid):
		problem.Write(w, http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgEventInvalid, invalid.Error()))
	default:
		slog.Error("deliver an event", "err", err)
		problem.Write(w, http.StatusInternalServerError, reasons.Msg(reasons.MsgServerError))
	}
}

// signed reports whether the delivery's headers name a time within Window
// and carry the signature of hook's secret over its id, time and body, and
// answers hook's job, the id and the time. An unknown hook is checked
// against a random key, so it costs about what a known one does.
func (h *Receiver) signed(r *http.Request, hookID string, body []byte) (jobID, id string, at time.Time, ok bool) {
	id, ts := r.Header.Get(HeaderID), r.Header.Get(HeaderTimestamp)
	sig, hasPrefix := strings.CutPrefix(r.Header.Get(HeaderSignature), "sha256=")
	got, hexErr := hex.DecodeString(sig)
	secs, tsErr := strconv.ParseInt(ts, 10, 64)
	jobID, secret, err := h.DB.Events().ByHook(r.Context(), hookID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			slog.Error("read an event address", "err", err)
		}
		secret = make([]byte, 32)
		_, _ = rand.Read(secret)
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(id + "." + ts + "."))
	mac.Write(body)
	match := hmac.Equal(mac.Sum(nil), got)
	at = time.Unix(secs, 0)
	now := h.Now()
	fresh := tsErr == nil && !at.Before(now.Add(-Window)) && !at.After(now.Add(Window))
	return jobID, id, at, err == nil && hasPrefix && hexErr == nil && fresh && match
}

// notFound is the one answer for an address that does not take this
// delivery.
func notFound(w http.ResponseWriter) {
	problem.Write(w, http.StatusNotFound, reasons.Msg(reasons.MsgNoSuchAddress))
}
