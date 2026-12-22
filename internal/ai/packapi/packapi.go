// Package packapi is a client of the LLM serving pack's key manager. Every
// call carries a person's own token as the bearer; it is never logged or put
// in an error.
package packapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	modelsPath  = "/api/models"
	myLimitPath = "/api/limits/me"
	// maxBody caps what one key manager answer may be.
	maxBody = 4 << 20
	// defaultTimeout bounds a call when the Client has no HTTP client.
	defaultTimeout = 10 * time.Second
)

// The key manager's limits admin routes (pack contract P8), the only paths
// Forward calls. A group or subject never goes in the path: it travels in
// the body (PUT) or the query (DELETE).
const (
	PathLimits  = "/api/limits"
	PathDefault = "/api/limits/default"
	PathGroups  = "/api/limits/groups"
	PathPeople  = "/api/limits/people"
)

// forwardRoutes is the set of method and path Forward accepts: exactly the
// key manager's limits admin routes.
var forwardRoutes = map[string]map[string]bool{
	PathLimits:  {http.MethodGet: true},
	PathDefault: {http.MethodPut: true, http.MethodDelete: true},
	PathGroups:  {http.MethodPut: true, http.MethodDelete: true},
	PathPeople:  {http.MethodPut: true, http.MethodDelete: true},
}

// ErrLimitsOff is MyLimit's error when the key manager has its limits API
// off: it answers every limits route 404.
var ErrLimitsOff = errors.New("packapi: the key manager's limits are off")

// Client calls the key manager at BaseURL. A nil HTTP means a client with a
// 10 second timeout. Redirects are never followed, so the bearer goes only to
// the address it was configured for.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// entry is the part of one GET /api/models entry the client reads. The key
// manager encodes its ModelInfo without JSON tags, so the keys are the Go
// field names.
type entry struct {
	ModelName   string   `json:"ModelName"`
	Passthrough bool     `json:"Passthrough"`
	Models      []string `json:"Models"`
}

// Models returns the model ids the key manager lists for the bearer's owner,
// in its order, each once. An entry's Models are its ids; an entry that is
// not a passthrough and has no Models (a key manager from before Models)
// gives its ModelName. A passthrough's ModelName is its provider host, so a
// catch-all passthrough with no declared ids adds nothing.
func (c *Client) Models(ctx context.Context, bearer string) ([]string, error) {
	raw, err := c.get(ctx, bearer, modelsPath)
	if err != nil {
		return nil, err
	}
	// The decode error's cause is left out on purpose: it can quote bytes of
	// the answer.
	var answer struct {
		Models json.RawMessage `json:"models"` // nil when the key is missing, "null" when null
	}
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Models == nil {
		return nil, fmt.Errorf("packapi: GET %s: answer is not a model list", modelsPath)
	}
	var entries []entry // null leaves it empty: a person with no models
	if err := json.Unmarshal(answer.Models, &entries); err != nil {
		return nil, fmt.Errorf("packapi: GET %s: answer is not a model list", modelsPath)
	}
	out := []string{}
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, e := range entries {
		switch {
		case len(e.Models) > 0:
			for _, id := range e.Models {
				add(id)
			}
		case !e.Passthrough:
			add(e.ModelName)
		}
	}
	return out, nil
}

// Limit is the bearer owner's spend this calendar month (UTC) and the limit
// that applies to them, from the key manager's GET /api/limits/me.
type Limit struct {
	Spent, Limit string // decimal USD; Limit "" when there is none
	Source       string // person, group, default, none
	ResetsAt     time.Time
	Over         bool
}

// MyLimit returns the bearer owner's spend and limit. A key manager with
// limits off answers 404, which is ErrLimitsOff.
func (c *Client) MyLimit(ctx context.Context, bearer string) (Limit, error) {
	resp, err := c.send(ctx, bearer, http.MethodGet, myLimitPath, "", nil)
	if err != nil {
		return Limit{}, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return Limit{}, ErrLimitsOff
	default:
		return Limit{}, fmt.Errorf("packapi: GET %s answered %d", myLimitPath, resp.StatusCode)
	}
	raw, err := readBody(resp, http.MethodGet, myLimitPath)
	if err != nil {
		return Limit{}, err
	}
	// The decode error's cause is left out on purpose: it can quote bytes of
	// the answer.
	var answer struct {
		Spent    *string   `json:"spent"`
		Limit    *string   `json:"limit"` // null: no limit
		Source   string    `json:"source"`
		ResetsAt time.Time `json:"resetsAt"`
		Over     bool      `json:"over"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || answer.Spent == nil {
		return Limit{}, fmt.Errorf("packapi: GET %s: answer is not a limit", myLimitPath)
	}
	l := Limit{Spent: *answer.Spent, Source: answer.Source, ResetsAt: answer.ResetsAt, Over: answer.Over}
	if answer.Limit != nil {
		l.Limit = *answer.Limit
	}
	return l, nil
}

// Forward sends method to path, one of the key manager's limits admin
// routes (GET PathLimits; PUT or DELETE PathDefault, PathGroups or
// PathPeople), with the bearer, query and body (sent as JSON when not
// nil), and returns the key manager's status and body whatever the status.
// It escapes every query value itself, so a value such as a group path
// "/org/team-a" or a subject "a&b=c#d" reaches the key manager as one query
// value and never changes the route. Any other method or path is refused
// before a request is made. The error is for a call that got no answer.
func (c *Client) Forward(ctx context.Context, bearer, method, path string, query url.Values, body []byte) (status int, answer []byte, err error) {
	if !forwardRoutes[path][method] {
		return 0, nil, errors.New("packapi: not a limits route")
	}
	return c.do(ctx, bearer, method, path, query.Encode(), body)
}

// get sends GET path with the bearer and returns a 200 answer's body. Error
// texts carry the method, path and status, never the bearer or a body.
// The status is checked before the body is read, so an error answer keeps
// its status and does not wait for a slow body.
func (c *Client) get(ctx context.Context, bearer, path string) ([]byte, error) {
	resp, err := c.send(ctx, bearer, http.MethodGet, path, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("packapi: GET %s answered %d", path, resp.StatusCode)
	}
	return readBody(resp, http.MethodGet, path)
}

// do sends method path?rawQuery with the bearer and body (as JSON when not
// nil) and returns the status and the body, at most maxBody bytes. Error
// texts carry the method and path, never the bearer, the query or a body.
func (c *Client) do(ctx context.Context, bearer, method, path, rawQuery string, body []byte) (int, []byte, error) {
	resp, err := c.send(ctx, bearer, method, path, rawQuery, body)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := readBody(resp, method, path)
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, raw, nil
}

// send sends method path?rawQuery with the bearer and body (as JSON when not
// nil) and returns the answer, whose body the caller closes.
func (c *Client) send(ctx context.Context, bearer, method, path, rawQuery string, body []byte) (*http.Response, error) {
	target := strings.TrimSuffix(c.BaseURL, "/") + path
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	var reqBody io.Reader
	if body != nil {
		reqBody = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reqBody)
	if err != nil {
		// The cause is left out on purpose: it repeats the address, which may
		// carry userinfo.
		return nil, fmt.Errorf("packapi: %s %s: bad key manager address", method, path)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("packapi: %s %s: %w", method, path, unwrapTransport(err))
	}
	return resp, nil
}

// readBody reads resp's body, at most maxBody bytes.
func readBody(resp *http.Response, method, path string) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("packapi: %s %s: %w", method, path, unwrapTransport(err))
	}
	if len(raw) > maxBody {
		return nil, fmt.Errorf("packapi: %s %s: answer larger than %d bytes", method, path, maxBody)
	}
	return raw, nil
}

// client returns a copy of c.HTTP (or a default one) that does not follow
// redirects; the Client's own is left as it was.
func (c *Client) client() *http.Client {
	hc := http.Client{Timeout: defaultTimeout}
	if c.HTTP != nil {
		hc = *c.HTTP
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &hc
}

// unwrapTransport drops the *url.Error wrapper on purpose: it repeats the
// URL, which may carry userinfo. It keeps the cause (a timeout, a refused
// connection) for errors.Is.
func unwrapTransport(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
