package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"time"
)

// client calls the Tapas API as a signed-in person, the way the browser's
// chat does: a session cookie, and the header every write needs.
type client struct {
	base string
	http *http.Client
}

func newClient(base string) *client {
	jar, _ := cookiejar.New(nil)
	// No timeout of its own: a reply streams for minutes. Every call has a context.
	return &client{base: strings.TrimRight(base, "/"), http: &http.Client{Jar: jar}}
}

// statusError is an answer that was not 2xx.
type statusError struct {
	Status int
	Body   string
}

func (e *statusError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Body) }

func (c *client) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Javo-Request", "1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
		return nil, &statusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	return resp, nil
}

// do makes one call with a minute to answer, and reads a JSON answer into
// out when out is not nil.
func (c *client) do(ctx context.Context, method, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	resp, err := c.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *client) login(ctx context.Context, user, password string) error {
	return c.do(ctx, http.MethodPost, "/api/auth/local/login", map[string]string{"username": user, "password": password}, nil)
}

// app is an app as GET /api/workspaces gives it. Only the fields read here.
type app struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Template    string `json:"template"`
	Phase       string `json:"phase"`
	URL         string `json:"url"`
	Steps       []struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"steps"`
}

// stuck is the first step of a that has not passed, as "Type: Reason"; ""
// when every step passed.
func (a app) stuck() string {
	for _, s := range a.Steps {
		if s.Status != "True" {
			return s.Type + ": " + s.Reason
		}
	}
	return ""
}

// job is a job as GET /api/jobs gives it. Only the fields read here.
type job struct {
	Name     string          `json:"name"`
	Schedule json.RawMessage `json:"schedule"`
	LastRun  *struct {
		Outcome string `json:"outcome"`
	} `json:"lastRun"`
}

func (j job) scheduled() bool {
	s := strings.TrimSpace(string(j.Schedule))
	return s != "" && s != "null" && s != "{}"
}

func (c *client) apps(ctx context.Context) (map[string]app, error) {
	var out struct {
		Items []app `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/workspaces", nil, &out); err != nil {
		return nil, err
	}
	m := make(map[string]app, len(out.Items))
	for _, a := range out.Items {
		m[a.Name] = a
	}
	return m, nil
}

func (c *client) jobs(ctx context.Context) (map[string]job, error) {
	var out struct {
		Items []job `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/jobs", nil, &out); err != nil {
		return nil, err
	}
	m := make(map[string]job, len(out.Items))
	for _, j := range out.Items {
		m[j.Name] = j
	}
	return m, nil
}

// templates are the names of the templates the person may use, and whether
// each has a sample.
func (c *client) templates(ctx context.Context) (map[string]bool, error) {
	var out struct {
		Items []struct {
			Name   string          `json:"name"`
			Sample json.RawMessage `json:"sample"`
		} `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/templates", nil, &out); err != nil {
		return nil, err
	}
	m := make(map[string]bool, len(out.Items))
	for _, t := range out.Items {
		m[t.Name] = len(t.Sample) > 0 && string(t.Sample) != "null"
	}
	return m, nil
}

// waitApp polls the app until done says so or ctx ends, and returns it as
// last seen.
func (c *client) waitApp(ctx context.Context, name string, done func(app) bool) (app, error) {
	var a app
	for {
		if err := c.do(ctx, http.MethodGet, "/api/workspaces/"+name, nil, &a); err != nil {
			return a, err
		}
		if done(a) {
			return a, nil
		}
		select {
		case <-ctx.Done():
			return a, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// chatApp makes the person's chat app ready as the chat page does: created
// when there is none, started when it is stopped, then followed until it runs.
func (c *client) chatApp(ctx context.Context, templates map[string]bool) (string, error) {
	var st struct {
		Enabled  bool   `json:"enabled"`
		Template string `json:"template"`
		App      *struct {
			Name  string `json:"name"`
			Phase string `json:"phase"`
		} `json:"app"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/chat/status", nil, &st); err != nil {
		return "", err
	}
	if !st.Enabled || st.Template == "" {
		return "", errors.New("chat is off for this person")
	}
	name := ""
	switch {
	case st.App == nil:
		body := map[string]any{"displayName": "pi chat", "template": st.Template}
		if templates[st.Template] {
			body["sample"] = true
		}
		var made app
		if err := c.do(ctx, http.MethodPost, "/api/workspaces", body, &made); err != nil {
			return "", fmt.Errorf("create the chat app: %w", err)
		}
		name = made.Name
	case st.App.Phase == "Running":
		return st.App.Name, nil
	default:
		name = st.App.Name
		if err := c.do(ctx, http.MethodPost, "/api/workspaces/"+name+"/start", nil, nil); err != nil {
			return "", fmt.Errorf("start the chat app: %w", err)
		}
	}
	a, err := c.waitApp(ctx, name, func(a app) bool { return a.Phase == "Running" || a.Phase == "Failed" })
	if err != nil {
		return "", fmt.Errorf("wait for the chat app (%s, %s): %w", a.Phase, a.stuck(), err)
	}
	if a.Phase != "Running" {
		return "", fmt.Errorf("the chat app did not start (%s)", a.stuck())
	}
	return name, nil
}

// send sends a message to a conversation and gives every chunk of the
// reply's stream to each, until the stream ends. raw gets the chunks as
// they came, one per line.
func (c *client) send(ctx context.Context, conversation, text, model string, raw io.Writer, each func([]byte)) error {
	body := map[string]any{"text": text}
	if model != "" {
		body["model"] = model
	}
	resp, err := c.request(ctx, http.MethodPost, "/api/chat/conversations/"+conversation+"/messages", body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// One event can be megabytes: a tool call that writes a whole file.
	rd := bufio.NewReaderSize(resp.Body, 64<<10)
	for {
		line, err := rd.ReadBytes('\n')
		if data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:")); ok {
			data = bytes.TrimSpace(data)
			if string(data) == "[DONE]" {
				return nil
			}
			_, _ = raw.Write(append(data, '\n'))
			each(data)
		}
		if err == io.EOF {
			return errors.New("the stream ended without its finish")
		}
		if err != nil {
			return err
		}
	}
}
