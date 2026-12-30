package slackbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// maxAPIAnswer is the most read of an answer of Slack's: a page of a long
// thread, with all Slack says of each message.
const maxAPIAnswer = 8 << 20

// maxTries is how often a call Slack asks to slow down is tried.
const maxTries = 5

// client posts to Slack's Web API with the bot token.
type client struct {
	base string
	http *http.Client
	// wait is the first wait before a call that failed for a while is tried
	// again; each next wait is twice the one before.
	wait time.Duration
	// me is the app's own user, once asked for.
	me atomic.Value
}

// self is the Slack user the app posts as (auth.test).
func (c *client) self(ctx context.Context, token string) (string, error) {
	if id, ok := c.me.Load().(string); ok {
		return id, nil
	}
	var out struct {
		UserID string `json:"user_id"`
	}
	err := c.call(ctx, token, "auth.test", map[string]any{}, &out)
	if err == nil && out.UserID == "" {
		err = errors.New("auth.test: no user")
	}
	if err == nil {
		c.me.Store(out.UserID)
	}
	return out.UserID, err
}

// post posts m in the thread thread of channel, or in channel itself when
// that is "" (chat.postMessage), with the bot token token, and returns the
// message's ts. A message whose blocks Slack refuses is posted as its text
// alone, so an answer is not lost.
func (c *client) post(ctx context.Context, token, channel, thread string, m message) (string, error) {
	args := map[string]any{
		"channel": channel, "text": m.text,
		// Links are not unfurled: that would fetch pages an answer names.
		"unfurl_links": false, "unfurl_media": false,
	}
	if thread != "" {
		args["thread_ts"] = thread
	}
	if len(m.blocks) > 0 {
		args["blocks"] = m.blocks
	}
	var out struct {
		TS string `json:"ts"`
	}
	err := c.call(ctx, token, "chat.postMessage", args, &out)
	var refused *slackError
	if len(m.blocks) > 0 && errors.As(err, &refused) && (strings.HasPrefix(refused.code, "invalid_blocks") || strings.HasSuffix(refused.code, "too_long")) {
		slog.Warn("slack.blocks_refused", "channel", channel, "err", err)
		delete(args, "blocks")
		err = c.call(ctx, token, "chat.postMessage", args, &out)
	}
	return out.TS, err
}

// update has the app's own message ts in channel show m instead of all it
// showed (chat.update).
func (c *client) update(ctx context.Context, token, channel, ts string, m message) error {
	return c.call(ctx, token, "chat.update", updateArgs(channel, ts, m), nil)
}

// updateArgs are chat.update's arguments for the message ts to show m.
func updateArgs(channel, ts string, m message) map[string]any {
	blocks := m.blocks
	if blocks == nil {
		blocks = []any{}
	}
	return map[string]any{"channel": channel, "ts": ts, "text": m.text, "blocks": blocks}
}

// delete takes back the app's own message ts in channel (chat.delete).
func (c *client) delete(ctx context.Context, token, channel, ts string) error {
	return c.call(ctx, token, "chat.delete", map[string]any{"channel": channel, "ts": ts}, nil)
}

// slackError is Slack's answer that a call failed; after is how long to wait
// before the next, when it asks for that (status 429). unsent is that no
// connection to Slack was made, so it cannot have taken the call.
type slackError struct {
	method string
	status int
	code   string
	after  time.Duration
	unsent bool
}

func (e *slackError) Error() string { return fmt.Sprintf("%s: %d %s", e.method, e.status, e.code) }

// call asks Slack's method with args and decodes its answer into out,
// unless that is nil. Slack takes url.Values from the methods that read and
// JSON (a map) from those that write. A call that failed for a while
// (retry) is asked again, maxTries times in all, unless ctx ends before.
// The error never carries the token.
func (c *client) call(ctx context.Context, token, method string, args, out any) error {
	return c.retry(ctx, !slices.Contains(posts, method), func() error { return c.once(ctx, token, method, args, out) })
}

// posts are the methods that add a message: one Slack did not answer, or
// answered 5xx, may have been posted, so it is not sent again.
var posts = []string{"chat.postMessage", "chat.postEphemeral", "files.completeUploadExternal"}

// retry runs try until it succeeds or fails for good: a failure is for a
// while when Slack asked to slow down (429), when it waits as long as
// told, when the call never left, and, when again, when Slack did not answer
// or answered 5xx. For those it waits c.wait, doubled each time.
func (c *client) retry(ctx context.Context, again bool, try func() error) error {
	wait := c.wait
	for n := 1; ; n++ {
		err := try()
		var failed *slackError
		if !errors.As(err, &failed) || n == maxTries || failed.status != http.StatusTooManyRequests && !failed.unsent && (!again || failed.status != 0 && failed.status < 500) {
			return err
		}
		pause := wait
		if failed.status == http.StatusTooManyRequests {
			pause = failed.after
		}
		wait *= 2
		if end, ok := ctx.Deadline(); ok && time.Until(end) < pause {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
	}
}

// once is one try of call.
func (c *client) once(ctx context.Context, token, method string, args, out any) error {
	var body []byte
	kind := "application/json; charset=utf-8"
	if form, ok := args.(url.Values); ok {
		body, kind = []byte(form.Encode()), "application/x-www-form-urlencoded"
	} else {
		var err error
		if body, err = json.Marshal(args); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.base, "/")+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", kind)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		var dial *net.OpError
		return &slackError{method: method, code: "no answer", unsent: errors.As(err, &dial) && dial.Op == "dial"}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIAnswer))
	if err != nil {
		return &slackError{method: method, code: "no answer"}
	}
	var state struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &state); err != nil || !state.OK {
		return &slackError{method: method, status: resp.StatusCode, code: state.Error, after: retryAfter(resp.Header)}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// retryAfter is the wait h asks for, one second when it does not say and
// at most a minute.
func retryAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(h.Get("Retry-After"))
	if err != nil || n < 0 {
		return time.Second
	}
	return min(time.Duration(n)*time.Second, time.Minute)
}

// escape makes s plain text in a Slack message: Slack reads &, < and > as
// markup (links, mentions such as <!channel>).
func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// link is a Slack link to url labelled label.
func link(url, label string) string {
	return "<" + escape(url) + "|" + escape(label) + ">"
}

// connectFirst is the reply to a sender no person connected.
func connectFirst(product, publicURL string) string {
	return escape("Connect your Slack account in "+product+" first: ") + link(connectionsURL(publicURL), "Connected accounts")
}

// connectedTwice is the reply to a sender more than one person connected.
func connectedTwice(product, publicURL string) string {
	return escape("This Slack account is connected to more than one "+product+" account, so it cannot tell who you are. Disconnect it from the others in ") +
		link(connectionsURL(publicURL), "Connected accounts")
}

func connectionsURL(publicURL string) string {
	return strings.TrimRight(publicURL, "/") + "/settings/connections"
}
