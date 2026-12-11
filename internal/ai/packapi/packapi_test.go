package packapi_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/packapi"
)

const bearer = "person-token-abc123"

func TestModels(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		want    []string
		wantErr bool
	}{
		{
			name:   "an LLMModel entry gives its Models",
			status: http.StatusOK,
			body:   `{"models":[{"Name":"llama3","ModelName":"meta-llama/Meta-Llama-3-8B","Passthrough":false,"Models":["meta-llama/Meta-Llama-3-8B"]}]}`,
			want:   []string{"meta-llama/Meta-Llama-3-8B"},
		},
		{
			name:   "a passthrough's declared Models are flattened, its host is not a model",
			status: http.StatusOK,
			body: `{"models":[
				{"Name":"or","ModelName":"openrouter.ai","Passthrough":true,"Provider":"openrouter.ai","Models":["openrouter/anthropic/claude-sonnet:beta","gpt-4o"]},
				{"Name":"phi3","ModelName":"microsoft/Phi-3-mini","Passthrough":false,"Models":["microsoft/Phi-3-mini"]}]}`,
			want: []string{"openrouter/anthropic/claude-sonnet:beta", "gpt-4o", "microsoft/Phi-3-mini"},
		},
		{
			name:   "an entry that is not a passthrough with no Models falls back to ModelName",
			status: http.StatusOK,
			body:   `{"models":[{"Name":"llama3","ModelName":"meta-llama/Meta-Llama-3-8B","Passthrough":false,"Models":null}]}`,
			want:   []string{"meta-llama/Meta-Llama-3-8B"},
		},
		{
			name:   "a catch-all passthrough with no declared ids adds nothing",
			status: http.StatusOK,
			body:   `{"models":[{"Name":"any","ModelName":"api.openai.com","Passthrough":true,"Models":null},{"Name":"x","ModelName":"x","Passthrough":false,"Models":["x"]}]}`,
			want:   []string{"x"},
		},
		{
			name:   "ids are de-duplicated in order and kept exactly",
			status: http.StatusOK,
			body:   `{"models":[{"Passthrough":true,"ModelName":"h","Models":["b","Gpt-4o","a"]},{"Passthrough":true,"ModelName":"h2","Models":["a","gpt-4o","b",""]}]}`,
			want:   []string{"b", "Gpt-4o", "a", "gpt-4o"},
		},
		{
			name:   "no entries is an empty list",
			status: http.StatusOK,
			body:   `{"models":[]}`,
			want:   []string{},
		},
		{
			name:   "models null is an empty list",
			status: http.StatusOK,
			body:   `{"models":null}`,
			want:   []string{},
		},
		{name: "an answer with no models key is an error", status: http.StatusOK, body: `{}`, wantErr: true},
		{name: "models that is not a list is an error", status: http.StatusOK, body: `{"models":"x"}`, wantErr: true},
		{name: "401 is an error", status: http.StatusUnauthorized, body: "bad token " + bearer, wantErr: true},
		{name: "403 is an error", status: http.StatusForbidden, body: "forbidden " + bearer, wantErr: true},
		{name: "500 is an error", status: http.StatusInternalServerError, body: "boom " + bearer, wantErr: true},
		{name: "503 is an error", status: http.StatusServiceUnavailable, body: "later", wantErr: true},
		{name: "an answer that is not JSON is an error", status: http.StatusOK, body: "<html>" + bearer, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotAuth, gotPath, gotMethod string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth, gotPath, gotMethod = r.Header.Get("Authorization"), r.URL.Path, r.Method
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := &packapi.Client{BaseURL: srv.URL + "/"}
			got, err := c.Models(context.Background(), bearer)
			if gotMethod != http.MethodGet || gotPath != "/api/models" {
				t.Errorf("called %s %s, want GET /api/models", gotMethod, gotPath)
			}
			if gotAuth != "Bearer "+bearer {
				t.Errorf("Authorization = %q, want the bearer", gotAuth)
			}
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Models() = %v, want an error", got)
				}
				for _, secret := range []string{bearer, tc.body} {
					if secret != "" && strings.Contains(err.Error(), secret) {
						t.Errorf("error %q carries the bearer or the answer body", err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("Models() error = %v", err)
			}
			if got == nil || !slices.Equal(got, tc.want) {
				t.Errorf("Models() = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestModelsDoesNotFollowRedirects(t *testing.T) {
	var reached bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/api/models", http.StatusFound)
	}))
	defer srv.Close()

	_, err := (&packapi.Client{BaseURL: srv.URL, HTTP: &http.Client{}}).Models(context.Background(), bearer)
	if err == nil {
		t.Error("a redirect answer is not a model list; want an error")
	}
	if reached {
		t.Error("the bearer followed a redirect")
	}
}

func TestModelsTransportErrorCarriesNoBearer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Close()
	_, err := (&packapi.Client{BaseURL: srv.URL}).Models(context.Background(), bearer)
	if err == nil || strings.Contains(err.Error(), bearer) {
		t.Errorf("Models() error = %v, want an error without the bearer", err)
	}
}

func TestMyLimit(t *testing.T) {
	resets := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		status  int
		body    string
		want    packapi.Limit
		wantErr bool
		offErr  bool // the error is ErrLimitsOff
	}{
		{
			name:   "limit null is no limit",
			status: http.StatusOK,
			body:   `{"subject":"s-1","spent":"1.25","limit":null,"source":"none","group":"","periodStart":"2026-12-01T00:00:00Z","resetsAt":"2027-01-01T00:00:00Z","currency":"USD","over":false}`,
			want:   packapi.Limit{Spent: "1.25", Limit: "", Source: "none", ResetsAt: resets},
		},
		{
			name:   "a group limit reached is over",
			status: http.StatusOK,
			body:   `{"subject":"s-1","spent":"10.00","limit":"10","source":"group","group":"/org/team-a","periodStart":"2026-12-01T00:00:00Z","resetsAt":"2027-01-01T00:00:00Z","currency":"USD","over":true}`,
			want:   packapi.Limit{Spent: "10.00", Limit: "10", Source: "group", ResetsAt: resets, Over: true},
		},
		{
			name:   "a limit of 0 is kept as 0, not as no limit",
			status: http.StatusOK,
			body:   `{"subject":"s-1","spent":"0","limit":"0","source":"person","group":"","periodStart":"2026-12-01T00:00:00Z","resetsAt":"2027-01-01T00:00:00Z","currency":"USD","over":true}`,
			want:   packapi.Limit{Spent: "0", Limit: "0", Source: "person", ResetsAt: resets, Over: true},
		},
		{
			name:    "404 (limits off in the pack) is ErrLimitsOff",
			status:  http.StatusNotFound,
			body:    "404 page not found",
			wantErr: true,
			offErr:  true,
		},
		{name: "401 is an error", status: http.StatusUnauthorized, body: "unauthorized " + bearer, wantErr: true},
		{name: "403 is an error", status: http.StatusForbidden, body: "forbidden " + bearer, wantErr: true},
		{name: "500 is an error", status: http.StatusInternalServerError, body: "reading limits failed", wantErr: true},
		{name: "503 is an error", status: http.StatusServiceUnavailable, body: "spend unavailable", wantErr: true},
		{name: "an answer that is not JSON is an error", status: http.StatusOK, body: "<html>" + bearer, wantErr: true},
		{name: "an answer with no spent is an error", status: http.StatusOK, body: `{"limit":null,"source":"none","resetsAt":"2027-01-01T00:00:00Z","over":false}`, wantErr: true},
		{name: "a limit that is a JSON number is an error", status: http.StatusOK, body: `{"spent":"1","limit":10,"source":"person","resetsAt":"2027-01-01T00:00:00Z","over":false}`, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotAuth, gotPath, gotMethod string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth, gotPath, gotMethod = r.Header.Get("Authorization"), r.URL.Path, r.Method
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			got, err := (&packapi.Client{BaseURL: srv.URL + "/"}).MyLimit(context.Background(), bearer)
			if gotMethod != http.MethodGet || gotPath != "/api/limits/me" {
				t.Errorf("called %s %s, want GET /api/limits/me", gotMethod, gotPath)
			}
			if gotAuth != "Bearer "+bearer {
				t.Errorf("Authorization = %q, want the bearer", gotAuth)
			}
			if tc.wantErr {
				if err == nil {
					t.Fatalf("MyLimit() = %+v, want an error", got)
				}
				if errors.Is(err, packapi.ErrLimitsOff) != tc.offErr {
					t.Errorf("errors.Is(%v, ErrLimitsOff) = %v, want %v", err, !tc.offErr, tc.offErr)
				}
				for _, secret := range []string{bearer, tc.body} {
					if strings.Contains(err.Error(), secret) {
						t.Errorf("error %q carries the bearer or the answer body", err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("MyLimit() error = %v", err)
			}
			if got != tc.want {
				t.Errorf("MyLimit() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestForward(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		query  url.Values
		body   []byte
		status int
		answer string

		wantPath     string
		wantRawQuery string
		wantQuery    url.Values // as the pack reads it
	}{
		{
			name: "GET the list relays 200 and its body", method: http.MethodGet, path: packapi.PathLimits,
			status: http.StatusOK, answer: `{"default":null,"groups":[],"people":[]}`,
			wantPath: "/api/limits", wantQuery: url.Values{},
		},
		{
			name: "PUT the default relays 200 and the stored entry", method: http.MethodPut, path: packapi.PathDefault,
			body: []byte(`{"limit":"5"}`), status: http.StatusOK, answer: `{"limit":"5"}`,
			wantPath: "/api/limits/default", wantQuery: url.Values{},
		},
		{
			name: "a group path travels as one escaped query value", method: http.MethodDelete, path: packapi.PathGroups,
			query: url.Values{"group": {"/org/team-a"}}, status: http.StatusNoContent,
			wantPath: "/api/limits/groups", wantRawQuery: "group=%2Forg%2Fteam-a", wantQuery: url.Values{"group": {"/org/team-a"}},
		},
		{
			name: "a subject with reserved characters travels as one escaped query value", method: http.MethodDelete, path: packapi.PathPeople,
			query: url.Values{"subject": {"a&b=c#d"}}, status: http.StatusNoContent,
			wantPath: "/api/limits/people", wantRawQuery: "subject=a%26b%3Dc%23d", wantQuery: url.Values{"subject": {"a&b=c#d"}},
		},
		{
			name: "a 400 is relayed with its body", method: http.MethodPut, path: packapi.PathGroups,
			body: []byte(`{"group":"g","limit":10}`), status: http.StatusBadRequest, answer: "bad request: limit must be a non-negative decimal string\n",
			wantPath: "/api/limits/groups", wantQuery: url.Values{},
		},
		{
			name: "a 403 is relayed with its body", method: http.MethodPut, path: packapi.PathPeople,
			body: []byte(`{"subject":"s","limit":"1","name":"ann"}`), status: http.StatusForbidden, answer: "forbidden: not a limits admin\n",
			wantPath: "/api/limits/people", wantQuery: url.Values{},
		},
		{
			name: "a 404 (limits off) is relayed", method: http.MethodGet, path: packapi.PathLimits,
			status: http.StatusNotFound, answer: "404 page not found\n",
			wantPath: "/api/limits", wantQuery: url.Values{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotAuth, gotMethod, gotPath, gotRawPath, gotRawQuery, gotType string
			var gotQuery url.Values
			var gotBody []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth, gotMethod, gotPath, gotRawPath = r.Header.Get("Authorization"), r.Method, r.URL.Path, r.URL.RawPath
				gotRawQuery, gotQuery, gotType = r.URL.RawQuery, r.URL.Query(), r.Header.Get("Content-Type")
				gotBody, _ = io.ReadAll(r.Body)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.answer))
			}))
			defer srv.Close()

			status, answer, err := (&packapi.Client{BaseURL: srv.URL + "/"}).Forward(context.Background(), bearer, tc.method, tc.path, tc.query, tc.body)
			if err != nil {
				t.Fatalf("Forward() error = %v", err)
			}
			if status != tc.status || string(answer) != tc.answer {
				t.Errorf("Forward() = %d %q, want %d %q", status, answer, tc.status, tc.answer)
			}
			if gotAuth != "Bearer "+bearer {
				t.Errorf("Authorization = %q, want the bearer", gotAuth)
			}
			if gotMethod != tc.method || gotPath != tc.wantPath || gotRawPath != "" {
				t.Errorf("pack got %s %s (raw path %q), want %s %s", gotMethod, gotPath, gotRawPath, tc.method, tc.wantPath)
			}
			if tc.wantRawQuery != "" && gotRawQuery != tc.wantRawQuery {
				t.Errorf("raw query = %q, want %q", gotRawQuery, tc.wantRawQuery)
			}
			if !maps.EqualFunc(gotQuery, tc.wantQuery, slices.Equal) {
				t.Errorf("query = %v, want %v", gotQuery, tc.wantQuery)
			}
			if string(gotBody) != string(tc.body) {
				t.Errorf("pack got body %q, want %q", gotBody, tc.body)
			}
			if tc.body != nil && gotType != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", gotType)
			}
		})
	}
}

func TestForwardRefusesAPathThatIsNotAConstant(t *testing.T) {
	tests := []struct {
		name string
		path string
	}{
		{name: "the keys API", path: "/api/keys"},
		{name: "my limit (not an admin route)", path: "/api/limits/me"},
		{name: "a group in the path", path: packapi.PathGroups + "/org/team-a"},
		{name: "a query in the path", path: packapi.PathPeople + "?subject=x"},
		{name: "a dot segment", path: "/api/limits/../keys"},
		{name: "empty", path: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reached := false
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
			defer srv.Close()

			status, answer, err := (&packapi.Client{BaseURL: srv.URL}).Forward(context.Background(), bearer, http.MethodGet, tc.path, nil, nil)
			if err == nil {
				t.Errorf("Forward(%q) = %d %q, want an error", tc.path, status, answer)
			}
			if err != nil && strings.Contains(err.Error(), bearer) {
				t.Errorf("error %q carries the bearer", err)
			}
			if reached {
				t.Error("a request reached the pack")
			}
		})
	}
}

func TestLimitCallsDoNotFollowRedirectsOrLeakTheBearer(t *testing.T) {
	calls := []struct {
		name string
		call func(c *packapi.Client) (status int, err error)
		// redirected checks what the call returns when the pack answers 302.
		redirected func(t *testing.T, status int, err error)
	}{
		{
			name: "MyLimit",
			call: func(c *packapi.Client) (int, error) {
				_, err := c.MyLimit(context.Background(), bearer)
				return 0, err
			},
			redirected: func(t *testing.T, _ int, err error) {
				if err == nil || !strings.Contains(err.Error(), "answered 302") {
					t.Errorf("MyLimit() error = %v, want one that says answered 302", err)
				}
			},
		},
		{
			name: "Forward",
			call: func(c *packapi.Client) (int, error) {
				status, _, err := c.Forward(context.Background(), bearer, http.MethodGet, packapi.PathLimits, nil, nil)
				return status, err
			},
			redirected: func(t *testing.T, status int, err error) {
				if err != nil || status != http.StatusFound {
					t.Errorf("Forward() = %d, %v, want the 302 relayed", status, err)
				}
			},
		},
	}
	for _, tc := range calls {
		t.Run(tc.name+" redirect", func(t *testing.T) {
			reached := false
			other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
			defer other.Close()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
			}))
			defer srv.Close()
			status, err := tc.call(&packapi.Client{BaseURL: srv.URL, HTTP: &http.Client{}})
			tc.redirected(t, status, err)
			if reached {
				t.Error("the bearer followed a redirect")
			}
		})
		t.Run(tc.name+" transport error", func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			srv.Close()
			_, err := tc.call(&packapi.Client{BaseURL: srv.URL})
			if err == nil || strings.Contains(err.Error(), bearer) {
				t.Errorf("error = %v, want an error without the bearer", err)
			}
		})
	}
}

func TestForwardRefusesAMethodThePackDoesNotServe(t *testing.T) {
	tests := []struct {
		method string
		path   string
	}{
		{method: http.MethodPut, path: packapi.PathLimits},
		{method: http.MethodDelete, path: packapi.PathLimits},
		{method: http.MethodGet, path: packapi.PathDefault},
		{method: http.MethodGet, path: packapi.PathGroups},
		{method: http.MethodGet, path: packapi.PathPeople},
		{method: http.MethodPost, path: packapi.PathPeople},
		{method: http.MethodPatch, path: packapi.PathGroups},
		{method: "put", path: packapi.PathDefault},
		{method: "", path: packapi.PathLimits},
		{method: "GET /x", path: packapi.PathLimits},
		{method: "BAD\r\nX: y", path: packapi.PathDefault},
	}
	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			reached := false
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
			defer srv.Close()

			status, answer, err := (&packapi.Client{BaseURL: srv.URL}).Forward(context.Background(), bearer, tc.method, tc.path, nil, nil)
			if err == nil {
				t.Errorf("Forward(%q, %q) = %d %q, want an error", tc.method, tc.path, status, answer)
			}
			if reached {
				t.Error("a request reached the pack")
			}
		})
	}
}

func TestModelsKeepsTheStatusOfASlowErrorAnswer(t *testing.T) {
	tests := []struct {
		name   string
		status int
	}{
		{name: "500 with a body that never ends", status: http.StatusInternalServerError},
		{name: "403 with a body that never ends", status: http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte("partial " + bearer))
				w.(http.Flusher).Flush()
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}))
			defer srv.Close()
			defer close(release)

			_, err := (&packapi.Client{BaseURL: srv.URL, HTTP: &http.Client{Timeout: 2 * time.Second}}).Models(context.Background(), bearer)
			want := fmt.Sprintf("answered %d", tc.status)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("Models() error = %v, want one that says %s", err, want)
			}
			if err != nil && strings.Contains(err.Error(), bearer) {
				t.Errorf("error %q carries the bearer", err)
			}
		})
	}
}
