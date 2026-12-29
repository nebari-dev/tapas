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
	"regexp"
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

// homeDir is where a person's home is in their apps, as the agent sees it.
const homeDir = "/home/user/"

// markdownLink is a link or an image in Markdown: what is before its
// address, the address, and its end.
var markdownLink = regexp.MustCompile(`(\[[^\]\n]*\]\()<?([^)\s>]+)>?(\))`)

// homeFile is the path in the home of the file that target, a link the
// agent wrote, stands for, "" when it stands for none. The agent does not
// always know the page a file has, so a path in the home will do, and so
// will one under /files/.
func homeFile(target, base string) string {
	u, err := url.Parse(strings.TrimPrefix(target, base))
	if err != nil || u.Scheme != "" || u.Host != "" {
		return ""
	}
	p := u.Path
	switch {
	case p == "/files/view":
		p = u.Query().Get("path")
	case strings.HasPrefix(p, "/files/"):
		p = strings.TrimPrefix(p, "/files/")
	case strings.HasPrefix(p, homeDir):
		p = strings.TrimPrefix(p, homeDir)
	case strings.HasPrefix(p, "/"):
		return ""
	}
	p = strings.TrimPrefix(p, "./")
	// A folder is no file to send, and what is hidden may hold keys.
	if path.Clean(p) != p || path.Ext(p) == "" ||
		slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool { return s == "" || s[0] == '.' }) {
		return ""
	}
	return p
}

// withLinks is markdown, an answer, with its links to the platform's own
// pages made whole, so they open from Slack, and the files of the home it
// links to, each once. Code blocks are left as they are.
func (h *Handler) withLinks(markdown string) (string, []string) {
	base := strings.TrimRight(h.c.PublicURL, "/")
	var files []string
	code := false
	lines := strings.Split(markdown, "\n")
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			code = !code
		}
		if code {
			continue
		}
		lines[i] = markdownLink.ReplaceAllStringFunc(l, func(s string) string {
			m := markdownLink.FindStringSubmatch(s)
			if p := homeFile(m[2], base); p != "" {
				if !slices.Contains(files, p) {
					files = append(files, p)
				}
				return m[1] + base + "/files/view?path=" + url.QueryEscape(p) + m[3]
			}
			if strings.HasPrefix(m[2], "/") && !strings.HasPrefix(m[2], "//") {
				return m[1] + base + m[2] + m[3]
			}
			return s
		})
	}
	return strings.Join(lines, "\n"), files
}

// share posts the files at paths in the home of the person in pctx in m's
// thread, which is in their direct messages, so only they get them. One
// that cannot be posted is said; one that cannot be opened is logged.
func (h *Handler) share(ctx, pctx context.Context, m Message, paths []string) {
	keys, err := h.keys.load()
	if len(paths) == 0 || err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, shareTimeout)
	defer cancel()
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
			err = h.api.upload(ctx, keys.token, m.Channel, m.ThreadTS, name, size, body)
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
		h.reply(ctx, m, escape("I could not post "+name+" here"+why+"Its link opens it in "+h.c.Product+"."))
	}
	if n := len(paths) - maxShared; n > 0 {
		h.reply(ctx, m, fmt.Sprintf("I posted the first %d files. The answer links to the rest.", maxShared))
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
