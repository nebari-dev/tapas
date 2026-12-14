package admin_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/apitest"
)

type agentStatus struct {
	Mode, Model         string
	Models, ImageModels []string
}

// Models saved on the page replace the platform config's: the page, the
// agent status every person reads, and the audit log follow them, and
// going back to the platform config brings its lists back.
func TestAISettingsSaveTheChatModels(t *testing.T) {
	t.Parallel()
	c := helm("openai")
	c.Agent.Models = []string{"helm/fast"}
	f, _ := aiFixture(t, c)
	admin, member := f.Session(apitest.AdminID, "javo-admins"), f.Session(apitest.PlanOwner)
	body := `{"model":"vendor/a","models":["vendor/b","vendor/c"],"imageModels":["vendor/a","vendor/c"]}`
	if w := f.Do("PUT", "/api/admin/ai/agent", body, member); w.Code != http.StatusForbidden {
		t.Fatalf("a member saved: %d %s", w.Code, w.Body)
	}
	w := f.Do("PUT", "/api/admin/ai/agent", body, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	v := apitest.Decode[aiView](t, w)
	if v.Overridden || !v.Agent.Overridden || !slices.Equal(v.Agent.Models, []string{"vendor/a", "vendor/b", "vendor/c"}) ||
		!slices.Equal(v.Agent.ImageModels, []string{"vendor/a", "vendor/c"}) || !slices.Equal(v.Agent.Config.Models, []string{"helm/model", "helm/fast"}) {
		t.Fatalf("view %+v", v)
	}
	st := apitest.Decode[agentStatus](t, f.Do("GET", "/api/ai/agent", "", member))
	if st.Model != "vendor/a" || !slices.Equal(st.Models, []string{"vendor/a", "vendor/b", "vendor/c"}) || !slices.Equal(st.ImageModels, []string{"vendor/a", "vendor/c"}) {
		t.Fatalf("agent status %+v", st)
	}
	if audit := f.Do("GET", "/api/admin/audit", "", admin).Body.String(); !strings.Contains(audit, "ai.models.update") {
		t.Errorf("not audited: %.300s", audit)
	}
	if w := f.Do("DELETE", "/api/admin/ai/agent", "", admin); w.Code != http.StatusNoContent {
		t.Fatalf("reset: %d %s", w.Code, w.Body)
	}
	if st := apitest.Decode[agentStatus](t, f.Do("GET", "/api/ai/agent", "", member)); st.Model != "helm/model" || !slices.Equal(st.Models, []string{"helm/model", "helm/fast"}) {
		t.Fatalf("after reset %+v", st)
	}
}

func TestAISettingsRefuseBadChatModels(t *testing.T) {
	t.Parallel()
	f, _ := aiFixture(t, helm("openai"))
	admin := f.Session(apitest.AdminID, "javo-admins")
	for body, location := range map[string]string{
		`{"model":"","models":[]}`:                         "body.model",
		`{"model":"a","models":["b\nc"]}`:                  "body.models[0]",
		`{"model":"a","models":["b"],"imageModels":["c"]}`: "body.imageModels[0]",
	} {
		w := f.Do("PUT", "/api/admin/ai/agent", body, admin)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"location":"`+location+`"`) {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	// An anthropic config has no agent endpoint to save models for.
	g, _ := aiFixture(t, helm("anthropic"))
	if w := g.Do("PUT", "/api/admin/ai/agent", `{"model":"a"}`, g.Session(apitest.AdminID, "javo-admins")); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("anthropic: %d %s", w.Code, w.Body)
	}
}

type providerModels struct {
	Models []struct {
		ID     string
		Images *bool
	}
	Error string
}

// The page lists the provider's models, and which take images where the
// provider says; a provider that does not list them is said in error, not
// as a failure of the page.
func TestAISettingsListTheProvidersModels(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"data":[{"id":"vendor/sees","architecture":{"input_modalities":["image","text"]}},{"id":"local/plain"}]}`))
	}))
	t.Cleanup(srv.Close)
	c := helm("openai")
	c.BaseURL = srv.URL + "/v1"
	f, _ := aiFixture(t, c)
	admin := f.Session(apitest.AdminID, "javo-admins")
	if w := f.Do("GET", "/api/admin/ai/models", "", f.Session(apitest.PlanOwner)); w.Code != http.StatusForbidden {
		t.Fatalf("a member listed: %d", w.Code)
	}
	got := apitest.Decode[providerModels](t, f.Do("GET", "/api/admin/ai/models", "", admin))
	if got.Error != "" || len(got.Models) != 2 || got.Models[0].ID != "local/plain" || got.Models[0].Images != nil || got.Models[1].Images == nil || !*got.Models[1].Images {
		t.Fatalf("models %+v", got)
	}
	c2 := helm("openai")
	c2.BaseURL = srv.URL + "/none"
	g, _ := aiFixture(t, c2)
	w := g.Do("GET", "/api/admin/ai/models", "", g.Session(apitest.AdminID, "javo-admins"))
	if got := apitest.Decode[providerModels](t, w); w.Code != http.StatusOK || len(got.Models) != 0 || got.Error == "" {
		t.Fatalf("no list: %d %+v", w.Code, got)
	}
}
