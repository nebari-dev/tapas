package slackbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
)

// maxAPIAnswer is the most read of an answer of Slack's: a page of a long
// thread, with all Slack says of each message.
const maxAPIAnswer = 8 << 20

// client posts to Slack's Web API with the bot token.
type client struct {
	base string
	http *http.Client
}

// post posts m in the thread thread of channel, or in channel itself when
// that is "" (chat.postMessage), with the
// bot token token, and returns the message's ts. A message whose blocks
// Slack refuses is posted as its text alone, so an answer is never lost.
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

// update has the app's own message ts in channel say text instead of all it
// said (chat.update).
func (c *client) update(ctx context.Context, token, channel, ts, text string) error {
	return c.call(ctx, token, "chat.update", map[string]any{"channel": channel, "ts": ts, "text": text, "blocks": []any{}}, nil)
}

// delete takes back the app's own message ts in channel (chat.delete).
func (c *client) delete(ctx context.Context, token, channel, ts string) error {
	return c.call(ctx, token, "chat.delete", map[string]any{"channel": channel, "ts": ts}, nil)
}

// slackError is Slack's answer that a call failed.
type slackError struct {
	method string
	status int
	code   string
}

func (e *slackError) Error() string { return fmt.Sprintf("%s: %d %s", e.method, e.status, e.code) }

// call asks Slack's method with args and decodes its answer into out,
// unless that is nil. Slack takes url.Values from the methods that read and
// JSON (a map) from those that write. The error never carries the token.
func (c *client) call(ctx context.Context, token, method string, args, out any) error {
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
		return fmt.Errorf("%s: no answer", method)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIAnswer))
	if err != nil {
		return fmt.Errorf("%s: no answer", method)
	}
	var state struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &state); err != nil || !state.OK {
		return &slackError{method, resp.StatusCode, state.Error}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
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
