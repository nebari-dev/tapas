package aisettings_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nebari-dev/javo/internal/ai/aisettings"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// Models saved here replace the platform config's agent models everywhere
// they are read: the view, the agents' endpoint, the agent status and the
// controller. Resetting them brings the config's back; the provider and
// key stay the config's throughout.
func TestSavedModelsReplaceTheConfigs(t *testing.T) {
	ctx := context.Background()
	c := helm()
	c.Agent.ImageModels = []string{"helm/model"}
	l, b, db := newLive(t, c)
	controller := aisettings.AgentModelsOf(db, c)
	in := aisettings.ModelsInput{Model: "vendor/a", Models: []string{"vendor/b", "vendor/a", "vendor/c"}, ImageModels: []string{"vendor/c"}}
	if err := l.SaveModels(ctx, admin, in); err != nil {
		t.Fatal(err)
	}
	v, err := l.View(ctx)
	if err != nil || v.Overridden || !v.ModelsOverridden || !slices.Equal(v.AgentModels, []string{"vendor/a", "vendor/b", "vendor/c"}) ||
		!slices.Equal(v.ImageModels, []string{"vendor/c"}) || !slices.Equal(v.ConfigAgentModels, []string{"helm/model", "helm/extra"}) {
		t.Fatalf("view %+v, %v", v, err)
	}
	up, ok := l.Upstream(ctx)
	if !ok || up.Model != "vendor/a" || !slices.Equal(up.More, []string{"vendor/b", "vendor/c"}) || up.APIKey != configKey {
		t.Fatalf("upstream %+v", up)
	}
	if set := l.Agent(ctx); set.Model != "vendor/a" || !slices.Equal(set.More, []string{"vendor/b", "vendor/c"}) || !slices.Equal(set.Images, []string{"vendor/c"}) {
		t.Fatalf("agent set %+v", set)
	}
	if set, err := controller(ctx); err != nil || set.Model != "vendor/a" || !slices.Equal(set.Images, []string{"vendor/c"}) {
		t.Fatalf("controller sees %+v, %v", set, err)
	}
	// The other AI features keep the config's model.
	if back, _ := l.Backend(ctx); back.Model != "helm/model" || b.last().APIKey != configKey {
		t.Fatalf("backend %+v", back)
	}
	if err := l.ResetModels(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if set, _ := controller(ctx); set.Model != "helm/model" || !slices.Equal(set.More, []string{"helm/extra"}) || !slices.Equal(set.Images, []string{"helm/model"}) {
		t.Fatalf("after reset the controller sees %+v", set)
	}
	if v, _ := l.View(ctx); v.ModelsOverridden || !slices.Equal(v.AgentModels, []string{"helm/model", "helm/extra"}) {
		t.Fatalf("after reset %+v", v)
	}
}

// Saved models apply only where the agents have an endpoint: with an
// anthropic config there is none to save them for.
func TestModelsNeedAnAgentEndpoint(t *testing.T) {
	c := helm()
	c.Provider = "anthropic"
	l, _, db := newLive(t, c)
	err := l.SaveModels(context.Background(), admin, aisettings.ModelsInput{Model: "vendor/a"})
	if fe := (*aisettings.FieldError)(nil); !errors.As(err, &fe) || fe.Field != "model" || fe.Code != reasons.MsgAIModelsNoAgents {
		t.Fatalf("saved: %v", err)
	}
	if _, err := db.AIAgentModels().Get(context.Background()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stored: %v", err)
	}
}

func TestSaveModelsRefusesBadInput(t *testing.T) {
	ctx := context.Background()
	l, _, db := newLive(t, helm())
	many := make([]string, aisettings.MaxModels)
	for i := range many {
		many[i] = "m" + strings.Repeat("x", i)
	}
	for name, tc := range map[string]struct {
		in    aisettings.ModelsInput
		field string
	}{
		"no default":           {aisettings.ModelsInput{}, "model"},
		"padded default":       {aisettings.ModelsInput{Model: " a"}, "model"},
		"control in a model":   {aisettings.ModelsInput{Model: "a", Models: []string{"b\nc"}}, "models[0]"},
		"too many":             {aisettings.ModelsInput{Model: "a", Models: many}, "models"},
		"images not in models": {aisettings.ModelsInput{Model: "a", Models: []string{"b"}, ImageModels: []string{"c"}}, "imageModels[0]"},
	} {
		err := l.SaveModels(ctx, admin, tc.in)
		if fe := (*aisettings.FieldError)(nil); !errors.As(err, &fe) || fe.Field != tc.field {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := db.AIAgentModels().Get(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a refused save was stored: %v", err)
	}
}

// The provider's models are read from its /models with the key in force:
// OpenRouter's input_modalities say which take images, and a model that
// says nothing is unknown. The list is kept a while, per settings revision.
func TestProviderModelsSayWhichTakeImages(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+configKey {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"object":"list","data":[
			{"id":"vendor/sees","architecture":{"input_modalities":["text","image"]}},
			{"id":"vendor/reads","architecture":{"input_modalities":["text"]}},
			{"id":"local/plain","object":"model"},
			{"id":""}]}`))
	}))
	t.Cleanup(srv.Close)
	c := helm()
	c.BaseURL = srv.URL + "/v1"
	l, _, _ := newLive(t, c)
	ctx := context.Background()
	got, err := l.ProviderModels(ctx)
	yes, no := true, false
	want := []aisettings.ProviderModel{{ID: "local/plain"}, {ID: "vendor/reads", Images: &no}, {ID: "vendor/sees", Images: &yes}}
	if err != nil || len(got) != len(want) {
		t.Fatalf("models %+v, %v", got, err)
	}
	for i := range want {
		if got[i].ID != want[i].ID || (got[i].Images == nil) != (want[i].Images == nil) || (got[i].Images != nil && *got[i].Images != *want[i].Images) {
			t.Errorf("model %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	if _, err := l.ProviderModels(ctx); err != nil || calls.Load() != 1 {
		t.Fatalf("not kept: %d calls, %v", calls.Load(), err)
	}
}

// OpenRouter's context_length and top_provider.max_completion_tokens say a
// model's context window and longest answer; a model that says nothing, or
// null, or a number that is no count of tokens, leaves them unknown (0).
func TestProviderModelsSayTheirTokenLimits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"data":[
			{"id":"vendor/long","context_length":1000000,"top_provider":{"context_length":1000000,"max_completion_tokens":64000}},
			{"id":"vendor/open","context_length":262144,"top_provider":{"max_completion_tokens":null}},
			{"id":"vendor/odd","context_length":-5,"top_provider":{"max_completion_tokens":0}},
			{"id":"local/plain"}]}`))
	}))
	t.Cleanup(srv.Close)
	c := helm()
	c.BaseURL = srv.URL
	l, _, _ := newLive(t, c)
	got, err := l.ProviderModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	type limits struct{ context, output int }
	want := map[string]limits{"vendor/long": {1000000, 64000}, "vendor/open": {262144, 0}, "vendor/odd": {}, "local/plain": {}}
	if len(got) != len(want) {
		t.Fatalf("models %+v", got)
	}
	for _, m := range got {
		if w := want[m.ID]; m.Context != w.context || m.MaxOutput != w.output {
			t.Errorf("%s: context %d, output %d; want %+v", m.ID, m.Context, m.MaxOutput, w)
		}
	}
}

// A llama.cpp server lists the window it serves each request with
// (meta.n_ctx, its slot's context) and the one the model was trained with
// (meta.n_ctx_train; context_length in router mode). Only the first is how
// long a request may be: a longer one is refused (exceed_context_size_error).
// Shaped as llama.cpp v1.2.0 answers (tools/server/server-context.cpp,
// get_res_model_info; server-models.cpp).
func TestProviderModelsReadLlamaCppsServedWindow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"object":"list","data":[
			{"id":"qwen.gguf","object":"model","owned_by":"llamacpp","meta":{"n_ctx":65536,"n_ctx_train":262144,"n_vocab":151936}},
			{"id":"router/qwen","object":"model","owned_by":"llamacpp","context_length":262144,"status":{"value":"unloaded"}},
			{"id":"vendor/meta","owned_by":"vendor","meta":{"n_ctx":4096}}]}`))
	}))
	t.Cleanup(srv.Close)
	c := helm()
	c.BaseURL = srv.URL
	l, _, _ := newLive(t, c)
	got, err := l.ProviderModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Another server's meta is not llama.cpp's and says nothing.
	want := map[string]int{"qwen.gguf": 65536, "router/qwen": 262144, "vendor/meta": 0}
	if len(got) != len(want) {
		t.Fatalf("models %+v", got)
	}
	for _, m := range got {
		if m.Context != want[m.ID] {
			t.Errorf("%s: context %d, want %d", m.ID, m.Context, want[m.ID])
		}
	}
}

// A provider that does not list its models is an error, not an empty list.
func TestProviderModelsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	c := helm()
	c.BaseURL = srv.URL
	l, _, _ := newLive(t, c)
	if got, err := l.ProviderModels(context.Background()); err == nil {
		t.Fatalf("models %+v", got)
	}
}
