package slackbot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// client posts to Slack's Web API with the bot token.
type client struct {
	base string
	http *http.Client
}

// post posts text in the thread thread of channel (chat.postMessage) with
// the bot token token. The error never carries the token.
func (c *client) post(ctx context.Context, token, channel, thread, text string) error {
	body, err := json.Marshal(map[string]any{
		"channel": channel, "thread_ts": thread, "text": text,
		// Links are not unfurled: a reply's links are Tapas's own pages.
		"unfurl_links": false, "unfurl_media": false,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.base, "/")+"/chat.postMessage", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("chat.postMessage: no answer")
	}
	defer resp.Body.Close()
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil || !out.OK {
		return fmt.Errorf("chat.postMessage: %d %s", resp.StatusCode, out.Error)
	}
	return nil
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
