package codehostgithub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ext/codehost"
)

// OpenPull opens a pull request from the branch into the base the app runs
// from (the repository's default branch when the app names none), with the
// app's token.
func TestOpenPullCreatesFromTheBranch(t *testing.T) {
	var asked struct{ Title, Head, Base, Body string }
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/example-org/site", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"default_branch":"trunk"}`))
	})
	mux.HandleFunc("GET /repos/example-org/site/pulls", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("head") != "example-org:bob/dark" || r.URL.Query().Get("state") != "open" {
			t.Errorf("lookup query %v", r.URL.Query())
		}
		_, _ = w.Write([]byte(`[]`))
	})
	mux.HandleFunc("POST /repos/example-org/site/pulls", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer app-token" {
			t.Errorf("authorization %q", got)
		}
		_ = json.NewDecoder(r.Body).Decode(&asked)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(samePull(12, "head1", time.Now()))
	})
	got, err := host(t, mux, "").OpenPull(context.Background(), repoURL, "app-token", codehost.NewPull{Head: "bob/dark", Title: "Dark mode", Body: "by bob"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Number != 12 || got.HeadSHA != "head1" {
		t.Fatalf("got %+v", got)
	}
	if asked.Head != "bob/dark" || asked.Base != "trunk" || asked.Title != "Dark mode" || asked.Body != "by bob" {
		t.Fatalf("asked %+v", asked)
	}
}

// A pull request already open from the branch is the one: asking again
// (after a restart between opening and recording it) opens no second one.
func TestOpenPullFindsTheOneAlreadyOpen(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/example-org/site/pulls", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]pull{samePull(9, "head9", time.Now())})
	})
	mux.HandleFunc("POST /repos/example-org/site/pulls", func(w http.ResponseWriter, r *http.Request) {
		t.Error("opened a second pull request")
	})
	got, err := host(t, mux, "").OpenPull(context.Background(), repoURL, "app-token", codehost.NewPull{Head: "fix", Base: "main", Title: "Fix"})
	if err != nil || got.Number != 9 || got.HeadSHA != "head9" {
		t.Fatalf("got %+v %v", got, err)
	}
}

// Writing needs the app's own token: the platform's token, which reads
// public repositories, never opens a pull request.
func TestOpenPullNeverUsesThePlatformToken(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("platform"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := host(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("asked GitHub %s %s", r.Method, r.URL.Path)
	}), file)
	if _, err := h.OpenPull(context.Background(), repoURL, "", codehost.NewPull{Head: "fix", Base: "main", Title: "Fix"}); !errors.Is(err, codehost.ErrAuth) {
		t.Fatalf("err = %v, want ErrAuth", err)
	}
}

// GitHub's refusal (no such branch, nothing to merge) comes back with its
// words, for the person to read.
func TestOpenPullRefusalKeepsGitHubsWords(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/example-org/site/pulls", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	})
	mux.HandleFunc("POST /repos/example-org/site/pulls", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"message":"Validation Failed","errors":[{"resource":"PullRequest","field":"head","code":"invalid"}]}`))
	})
	_, err := host(t, mux, "").OpenPull(context.Background(), repoURL, "app-token", codehost.NewPull{Head: "nope", Base: "main", Title: "Fix"})
	if !errors.Is(err, codehost.ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
}
