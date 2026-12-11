package packapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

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
