// Package eventhooks receives events at an installed workflow copy's signed
// web address and hands each to store.Events.Deliver, which starts the run.
package eventhooks

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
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

// The headers of a delivery, as Standard Webhooks 1.0.0 has them
// (https://github.com/standard-webhooks/standard-webhooks/blob/main/spec/standard-webhooks.md):
// the sender's id for the event, the same each time it is tried; when it
// was sent, in Unix seconds; and a list of signatures, parted by spaces, of
// which one must be ours: "v1," and the base64 HMAC-SHA256, keyed with the
// bytes the address's secret encodes, of the id, ".", the time, "." and the
// raw body.
const (
	HeaderID        = "webhook-id"
	HeaderTimestamp = "webhook-timestamp"
	HeaderSignature = "webhook-signature"
)

// Window is how far a delivery's timestamp (Unix seconds) may be from the
// receiver's clock, either way: an older delivery is not taken, so one
// copied off the wire cannot be sent again later. Within it, the same id
// starts no second run.
const Window = 5 * time.Minute

// MaxBody is the largest event read (64 KiB).
const MaxBody = 64 << 10

// signedLimit bounds the signed deliveries of one address, and nothing else
// counts against it. unsignedLimit bounds the ones of one client (an IPv6
// client by its /64) that no address takes; a client past it is turned away
// before any database work.
var (
	signedLimit   = ratelimit.Spec{Every: 500 * time.Millisecond, Burst: 60}
	unsignedLimit = ratelimit.Spec{Every: 500 * time.Millisecond, Burst: 60}
)

// How long a sender is asked to wait: when the database does not answer,
// for a run that waits to start, and for the owner of a paused copy.
const (
	retryFault   = 30 * time.Second
	retryWaiting = time.Minute
	retryPaused  = 10 * time.Minute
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

// errUnsigned is a delivery no address takes.
var errUnsigned = errors.New("eventhooks: not signed for an address that takes events")

// ServeHTTP checks one delivery's size, time and signature, and its
// sender's rate, and delivers it.
func (h *Receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hookID := r.PathValue("hook")
	if !store.IsHookID(hookID) {
		notFound(w)
		return
	}
	// unsigned counts a delivery no address takes. Behind a proxy that is not
	// trusted every client looks the same, signed senders included: one
	// bucket for all would let anybody shut them out, so there is none.
	unsigned := func() {}
	if !ratelimit.SharedPeer(r, h.Trusted) {
		client := ratelimit.Bucket{Key: "client:" + ratelimit.AddrKey(ratelimit.ClientIP(r, h.Trusted)), Spec: unsignedLimit}
		if wait, ok := h.Limiter.Ready(client); !ok {
			refuse(w, http.StatusTooManyRequests, wait, reasons.MsgWebhookRateLimited)
			return
		}
		unsigned = func() { h.Limiter.Take(client) }
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		unsigned()
		problem.Write(w, http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgEventTooLarge))
		return
	case err != nil:
		unsigned()
		notFound(w)
		return
	}
	jobID, id, at, err := h.signed(r, hookID, body)
	switch {
	case errors.Is(err, errUnsigned):
		unsigned()
		notFound(w)
		return
	case err != nil:
		slog.Error("read an event address", "err", err)
		refuse(w, http.StatusServiceUnavailable, retryFault, reasons.MsgServerError)
		return
	}
	if wait, ok := h.Limiter.Take(ratelimit.Bucket{Key: "address:" + hookID, Spec: signedLimit}); !ok {
		refuse(w, http.StatusTooManyRequests, wait, reasons.MsgWebhookRateLimited)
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
	case errors.Is(err, store.ErrNotFound): // removed, or the copy deleted or moved meanwhile
		notFound(w)
	case errors.Is(err, store.ErrPaused):
		refuse(w, http.StatusServiceUnavailable, retryPaused, reasons.MsgEventsPaused)
	case errors.Is(err, store.ErrLimit):
		refuse(w, http.StatusTooManyRequests, h.Limit.Per, reasons.MsgEventsTooOften)
	case errors.Is(err, store.ErrEventsWaiting):
		refuse(w, http.StatusTooManyRequests, retryWaiting, reasons.MsgEventsWaiting)
	case errors.As(err, &invalid):
		problem.Write(w, http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgEventInvalid, invalid.Error()))
	default:
		slog.Error("deliver an event", "err", err)
		refuse(w, http.StatusServiceUnavailable, retryFault, reasons.MsgServerError)
	}
}

// signed is the job whose address hookID the delivery is signed for, with
// its id and time: the headers name a time within Window and hold a
// signature with one of the address's secrets. Anything else is
// errUnsigned. An unknown address is checked against a random secret, so it
// costs about what a known one does.
func (h *Receiver) signed(r *http.Request, hookID string, body []byte) (jobID, id string, at time.Time, err error) {
	id, ts, signatures := r.Header.Get(HeaderID), r.Header.Get(HeaderTimestamp), r.Header.Get(HeaderSignature)
	secs, err := strconv.ParseInt(ts, 10, 64)
	at = time.Unix(secs, 0)
	now := h.Now()
	if err != nil || id == "" || signatures == "" || at.Before(now.Add(-Window)) || at.After(now.Add(Window)) {
		return "", "", time.Time{}, errUnsigned
	}
	jobID, secrets, err := h.DB.Events().ByHook(r.Context(), hookID)
	known := err == nil
	if errors.Is(err, store.ErrNotFound) {
		random := make([]byte, 32)
		_, _ = rand.Read(random)
		secrets = []string{store.EventSecretPrefix + base64.StdEncoding.EncodeToString(random)}
	} else if err != nil {
		return "", "", time.Time{}, err
	}
	match := false
	for _, secret := range secrets {
		match = signedWith(secret, signatures, id, ts, body) || match
	}
	if !known || !match {
		return "", "", time.Time{}, errUnsigned
	}
	return jobID, id, at, nil
}

// signedWith reports whether signatures, the header's list, holds secret's
// over the delivery id sent at ts with body.
func signedWith(secret, signatures, id, ts string, body []byte) bool {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, store.EventSecretPrefix))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + ts + "."))
	mac.Write(body)
	want := []byte("v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	match := false
	for _, got := range strings.Fields(signatures) {
		match = hmac.Equal([]byte(got), want) || match
	}
	return match
}

// refuse answers status with msg, and when to try again.
func refuse(w http.ResponseWriter, status int, again time.Duration, msg reasons.MessageCode) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(again.Seconds()))))
	problem.Write(w, status, reasons.Msg(msg))
}

// notFound is the one answer for an address that does not take this
// delivery.
func notFound(w http.ResponseWriter) {
	problem.Write(w, http.StatusNotFound, reasons.Msg(reasons.MsgNoSuchAddress))
}
