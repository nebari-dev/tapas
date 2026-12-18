package codehostgithub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/nebari-dev/javo/internal/ext/codehost"
)

// MergePull merges the pull request at the head commit the merger saw,
// with a merge commit (the author's commits keep their author), using the
// app's token.
func TestMergePullMergesAtTheHeadSeen(t *testing.T) {
	var asked struct{ SHA, MergeMethod, CommitTitle string }
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /repos/example-org/site/pulls/12/merge", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer app-token" {
			t.Errorf("authorization %q", got)
		}
		var body struct {
			SHA         string `json:"sha"`
			MergeMethod string `json:"merge_method"`
			CommitTitle string `json:"commit_title"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked.SHA, asked.MergeMethod, asked.CommitTitle = body.SHA, body.MergeMethod, body.CommitTitle
		_, _ = w.Write([]byte(`{"sha":"merge1","merged":true,"message":"Pull Request successfully merged"}`))
	})
	commit, err := host(t, mux, "").MergePull(context.Background(), repoURL, "app-token", 12, "head1", "Dark mode (#12)")
	if err != nil || commit != "merge1" {
		t.Fatalf("got %q %v", commit, err)
	}
	if asked.SHA != "head1" || asked.MergeMethod != "merge" || asked.CommitTitle != "Dark mode (#12)" {
		t.Fatalf("asked %+v", asked)
	}
}

// A pull request that cannot be merged (a conflict) or whose head moved
// since the merger looked is refused with GitHub's words, never forced.
func TestMergePullRefusals(t *testing.T) {
	for _, tc := range []struct {
		code int
		body string
	}{
		{http.StatusMethodNotAllowed, `{"message":"Pull Request is not mergeable"}`},
		{http.StatusConflict, `{"message":"Head branch was modified. Review and try the merge again."}`},
	} {
		h := host(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.code)
			_, _ = w.Write([]byte(tc.body))
		}), "")
		if _, err := h.MergePull(context.Background(), repoURL, "app-token", 12, "head1", "x"); !errors.Is(err, codehost.ErrRefused) {
			t.Errorf("%d: err = %v, want ErrRefused", tc.code, err)
		}
	}
	h := host(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("asked GitHub without a token") }), "")
	if _, err := h.MergePull(context.Background(), repoURL, "", 12, "head1", "x"); !errors.Is(err, codehost.ErrAuth) {
		t.Fatalf("no token: %v", err)
	}
}
