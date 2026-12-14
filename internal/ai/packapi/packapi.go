// Package packapi is a client of the LLM serving pack's key manager. Every
// call carries a person's own token as the bearer; it is never logged or put
// in an error.
package packapi

import (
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
	modelsPath = "/api/models"
	// maxBody caps what one key manager answer may be.
	maxBody = 4 << 20
	// defaultTimeout bounds a call when the Client has no HTTP client.
	defaultTimeout = 10 * time.Second
)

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

// get sends GET path with the bearer and returns a 200 answer's body. Error
// texts carry the method, path and status, never the bearer or a body.
func (c *Client) get(ctx context.Context, bearer, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(c.BaseURL, "/")+path, nil)
	if err != nil {
		// The cause is left out on purpose: it repeats the address, which may
		// carry userinfo.
		return nil, fmt.Errorf("packapi: GET %s: bad key manager address", path)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/json")
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("packapi: GET %s: %w", path, unwrapTransport(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("packapi: GET %s answered %d", path, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("packapi: GET %s: %w", path, unwrapTransport(err))
	}
	if len(raw) > maxBody {
		return nil, fmt.Errorf("packapi: GET %s: answer larger than %d bytes", path, maxBody)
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
