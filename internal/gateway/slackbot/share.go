package slackbot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// sendables are those of an answer's files that may be sent.
func sendables(paths []string) []string {
	return slices.DeleteFunc(slices.Compact(slices.Clone(paths)), func(p string) bool { return !sendable(p) })
}

// share posts the files at paths in the home of the person in pctx in m's
// thread, which is in their direct messages, so only they get them. One
// that cannot be posted is said; one that cannot be opened is logged. It
// returns the SHA-256 of each one posted, by path.
func (h *Handler) share(ctx, pctx context.Context, m Message, paths []string) map[string]string {
	paths = sendables(paths)
	keys, err := h.keys.load()
	if len(paths) == 0 || err != nil {
		return nil
	}
	sums := map[string]string{}
	ctx, cancel := context.WithTimeout(ctx, shareTimeout)
	defer cancel()
	pctx, stop := context.WithTimeout(pctx, shareTimeout)
	defer stop()
	for _, p := range paths[:min(len(paths), maxShared)] {
		body, size, err := h.c.Chat.OpenFile(pctx, p)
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
			var up slackUpload
			var sum string
			if up, sum, err = h.api.put(ctx, keys.token, name, size, body); err == nil {
				err = h.api.complete(ctx, keys.token, m.Channel, m.ThreadTS, []slackUpload{up})
			}
			if err == nil {
				sums[p] = sum
			}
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
		h.reply(ctx, m, escape("I could not post "+name+" here"+strings.TrimSpace(why+h.kept(m, "It is"))))
	}
	if n := len(paths) - maxShared; n > 0 {
		h.reply(ctx, m, strings.TrimSpace(fmt.Sprintf("I posted the first %d files. ", maxShared)+h.kept(m, "The rest are")))
	}
	return sums
}

// kept says that which is in the person's files; "" in a channel, whose
// agent keeps none there.
func (h *Handler) kept(m Message, which string) string {
	if m.from.channel != "" && m.Channel == m.from.channel {
		return ""
	}
	return which + " in your files in " + h.c.Product + "."
}

// slackUpload is a file whose bytes Slack has, and nobody sees until it is
// shared (complete).
type slackUpload struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// put sends body, size bytes, to Slack as the file name, at the address
// Slack gives for it (files.getUploadURLExternal), and returns the SHA-256
// of what it sent.
func (c *client) put(ctx context.Context, token, name string, size int64, body io.Reader) (slackUpload, string, error) {
	sent := sha256.New()
	id, err := c.send(ctx, token, name, size, io.TeeReader(io.LimitReader(body, size), sent))
	return slackUpload{id, name}, hex.EncodeToString(sent.Sum(nil)), err
}

func (c *client) send(ctx context.Context, token, name string, size int64, body io.Reader) (string, error) {
	var to struct {
		URL string `json:"upload_url"`
		ID  string `json:"file_id"`
	}
	args := url.Values{"filename": {name}, "length": {strconv.FormatInt(size, 10)}}
	if err := c.call(ctx, token, "files.getUploadURLExternal", args, &to); err != nil {
		return "", err
	}
	u, ok := c.fileURL(to.URL)
	if !ok {
		return "", errors.New("slack upload: an address that is not Slack's")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), body)
	if err != nil {
		return "", errors.New("slack upload: no address")
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	// No timeout of its own: a large file takes long, and ctx bounds it.
	hc := &http.Client{Transport: c.http.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Do(req)
	if err != nil {
		// Its error would name the address.
		return "", errors.New("slack upload: no answer")
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("slack upload: %d", resp.StatusCode)
	}
	return to.ID, nil
}

// complete shares files, sent before (put), in the thread thread of
// channel, or in channel itself when that is ""
// (files.completeUploadExternal).
func (c *client) complete(ctx context.Context, token, channel, thread string, files []slackUpload) error {
	args := map[string]any{"files": files, "channel_id": channel}
	if thread != "" {
		args["thread_ts"] = thread
	}
	return c.call(ctx, token, "files.completeUploadExternal", args, nil)
}
