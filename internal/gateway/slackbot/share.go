package slackbot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
)

// What of an answer's files is posted in Slack: at most maxShared, each of
// at most maxSharedBytes, in shareTimeout for them all.
const (
	maxShared      = 5
	maxSharedBytes = 50 << 20
	shareTimeout   = 2 * time.Minute
)

// sendable reports whether p is a path in a home that may be sent: a plain
// one, with no hidden part, which may hold keys.
func sendable(p string) bool {
	return path.Clean(p) == p &&
		!slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool { return s == "" || s[0] == '.' })
}

// shareable are those of paths that may be sent, each once.
func shareable(paths []string) []string {
	return slices.DeleteFunc(slices.Compact(slices.Clone(paths)), func(p string) bool { return !sendable(p) })
}

// holdFiles marks the run in the conversation id private when an answer
// with the files paths would give others one from elsewhere in the home
// than the agent may (chat.API.Within): it may have named one without
// having read it.
func (h *Handler) holdFiles(pctx context.Context, m Message, id string, paths []string) {
	if at, ok := h.here(pctx, m); !ok || !at.inRoom() {
		return
	}
	for _, p := range shareable(paths) {
		in, err := h.c.Chat.Within(pctx, id, p)
		if err != nil {
			slog.Warn("slack.file_place", "person", m.Person, "err", err)
		}
		if in {
			continue
		}
		if err := h.c.DB.OpenRuns().PrivateRun(pctx, id, "your files", h.c.Now()); err != nil {
			slog.Error("slack.open_run", "err", err)
			h.leave(pctx, m, whyNotAnswer)
		}
		return
	}
}

// share posts the files at paths in the home of the person in pctx in m's
// thread, where the answer is. One that cannot be posted is said; one that
// cannot be opened is logged.
func (h *Handler) share(ctx, pctx context.Context, m Message, paths []string) {
	paths = shareable(paths)
	keys, err := h.keys.load()
	if len(paths) == 0 || err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, shareTimeout)
	defer cancel()
	for _, p := range paths[:min(len(paths), maxShared)] {
		at, ok := h.here(ctx, m)
		if !ok {
			return
		}
		open := h.c.Chat.OpenFile
		if at.inRoom() {
			open = func(ctx context.Context, p string) (io.ReadCloser, int64, error) {
				return h.c.Chat.OpenShown(ctx, m.stage.conversation, p)
			}
		}
		body, size, err := open(pctx, p)
		if at.inRoom() && errors.Is(err, chat.ErrAway) {
			// Only the chat app can give it to others.
			h.leave(ctx, m, whyNotAnswer)
			if _, ok = h.here(ctx, m); !ok {
				return
			}
			body, size, err = h.c.Chat.OpenFile(pctx, p)
		}
		if err != nil {
			slog.Warn("slack.file_unread", "person", m.Person, "err", err)
			continue
		}
		name := path.Base(p)
		why := ". "
		switch {
		case size == 0:
			err, why = errors.New("empty file"), ": it is empty. "
		case size > maxSharedBytes:
			err, why = errors.New("file too large"), ": it is over 50 MiB. "
		default:
			if at, ok = h.here(ctx, m); !ok {
				body.Close()
				return
			}
			err = h.api.upload(ctx, keys.token, at.Channel, at.ThreadTS, name, size, body)
		}
		body.Close()
		if err == nil {
			continue
		}
		slog.Warn("slack.file_not_posted", "person", m.Person, "err", err)
		var refused *slackError
		if errors.As(err, &refused) && refused.code == "missing_scope" {
			why = ": an admin must give the Slack app the files:write permission. "
		}
		h.reply(ctx, m, escape("I could not post "+name+" here"+why+"It is in your files in "+h.c.Product+"."))
	}
	if n := len(paths) - maxShared; n > 0 {
		h.reply(ctx, m, fmt.Sprintf("I posted the first %d files. The rest are in your files in %s.", maxShared, h.c.Product))
	}
}

// upload posts body, size bytes, as the file name in the thread thread of
// channel: Slack gives an address for the bytes (files.getUploadURLExternal)
// and shares the file once they are there (files.completeUploadExternal).
func (c *client) upload(ctx context.Context, token, channel, thread, name string, size int64, body io.Reader) error {
	var to struct {
		URL string `json:"upload_url"`
		ID  string `json:"file_id"`
	}
	args := url.Values{"filename": {name}, "length": {strconv.FormatInt(size, 10)}}
	if err := c.call(ctx, token, "files.getUploadURLExternal", args, &to); err != nil {
		return err
	}
	u, ok := c.fileURL(to.URL)
	if !ok {
		return errors.New("slack upload: an address that is not Slack's")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), io.LimitReader(body, size))
	if err != nil {
		return errors.New("slack upload: no address")
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	// No timeout of its own: a large file takes long, and ctx bounds it.
	hc := &http.Client{Transport: c.http.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Do(req)
	if err != nil {
		// Its error would name the address.
		return errors.New("slack upload: no answer")
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("slack upload: %d", resp.StatusCode)
	}
	return c.call(ctx, token, "files.completeUploadExternal", map[string]any{
		"files": []any{map[string]any{"id": to.ID, "title": name}}, "channel_id": channel, "thread_ts": thread,
	}, nil)
}
