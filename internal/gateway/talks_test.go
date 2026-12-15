package gateway_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/ai/aitest"
	"github.com/nebari-dev/javo/internal/ai/provider"
	"github.com/nebari-dev/javo/internal/gateway/apitest"
	"github.com/nebari-dev/javo/internal/gateway/talks"
	"github.com/nebari-dev/javo/internal/reasons"
)

type talkPartyJSON struct{ ID, DisplayName string }

type talkJSON struct {
	ID, Topic        string
	Starter, Invitee talkPartyJSON
}

type talkMessageJSON struct {
	Seq    int64
	Author string
	Role   string
	Text   string
}

type talkDetailJSON struct {
	Talk     talkJSON
	Messages []talkMessageJSON
}

// talksFixture is a gateway with talks on and alice, bob and carol signed
// in before; the cookies are their browser sessions, in that order.
func talksFixture(t *testing.T, o apitest.Options) (*apitest.Fixture, *http.Cookie, *http.Cookie, *http.Cookie) {
	t.Helper()
	o.Talks = true
	for _, u := range []string{"alice", "bob", "carol"} {
		o.People = append(o.People, apitest.SignedIn(u, time.Time{}))
	}
	f := apitest.New(t, o)
	return f, f.Session(apitest.PersonID("alice")), f.Session(apitest.PersonID("bob")), f.Session(apitest.PersonID("carol"))
}

func startTalk(t *testing.T, f *apitest.Fixture, c *http.Cookie, invitee, topic string) talkJSON {
	t.Helper()
	w := f.Do("POST", "/api/talks", `{"invitee":"`+invitee+`","topic":"`+topic+`"}`, c)
	if w.Code != http.StatusCreated {
		t.Fatalf("start talk: %d %s", w.Code, w.Body)
	}
	return apitest.Decode[talkJSON](t, w)
}

// Alice starts a talk with bob: both read it and write to it, in order.
func TestTalksBetweenTwoPeople(t *testing.T) {
	f, alice, bob, _ := talksFixture(t, apitest.Options{})
	talk := startTalk(t, f, alice, apitest.PersonID("bob"), "Release dates")
	if talk.Starter.ID != apitest.PersonID("alice") || talk.Invitee.ID != apitest.PersonID("bob") || talk.Invitee.DisplayName != "Bob" {
		t.Fatalf("talk = %+v", talk)
	}
	for _, c := range []*http.Cookie{alice, bob} {
		if w := f.Do("POST", "/api/talks/"+talk.ID+"/messages", `{"text":"my side"}`, c); w.Code != http.StatusCreated {
			t.Fatalf("post: %d %s", w.Code, w.Body)
		}
	}
	w := f.Do("GET", "/api/talks/"+talk.ID, "", bob)
	if w.Code != http.StatusOK {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	got := apitest.Decode[talkDetailJSON](t, w)
	if got.Talk.Topic != "Release dates" || len(got.Messages) != 2 ||
		got.Messages[0].Author != apitest.PersonID("alice") || got.Messages[1].Author != apitest.PersonID("bob") {
		t.Errorf("talk as bob = %+v", got)
	}
	w = f.Do("GET", "/api/talks", "", bob)
	if list := apitest.Decode[struct{ Items []talkJSON }](t, w); len(list.Items) != 1 || list.Items[0].ID != talk.ID {
		t.Errorf("bob's list = %d %s", w.Code, w.Body)
	}
}

// Nobody else reads or writes a talk, a platform admin included: they get
// the same answer as for a talk that does not exist, and see it in no list.
func TestTalksAreHiddenFromEveryoneElse(t *testing.T) {
	f, alice, _, carol := talksFixture(t, apitest.Options{})
	talk := startTalk(t, f, alice, apitest.PersonID("bob"), "Private")
	admin := f.Session(apitest.AdminID, "javo-admins")
	missing := f.Do("GET", "/api/talks/0194a3a0-0000-7000-8000-000000000000", "", carol)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing talk: %d %s", missing.Code, missing.Body)
	}
	for name, c := range map[string]*http.Cookie{"carol": carol, "admin": admin} {
		if w := f.Do("GET", "/api/talks/"+talk.ID, "", c); w.Code != http.StatusNotFound || w.Body.String() != missing.Body.String() {
			t.Errorf("%s reads: %d %s", name, w.Code, w.Body)
		}
		if w := f.Do("POST", "/api/talks/"+talk.ID+"/messages", `{"text":"let me in"}`, c); w.Code != http.StatusNotFound {
			t.Errorf("%s writes: %d %s", name, w.Code, w.Body)
		}
		w := f.Do("GET", "/api/talks", "", c)
		if list := apitest.Decode[struct{ Items []talkJSON }](t, w); w.Code != http.StatusOK || len(list.Items) != 0 {
			t.Errorf("%s lists: %d %s", name, w.Code, w.Body)
		}
	}
	w := f.Do("GET", "/api/talks/"+talk.ID, "", alice)
	if got := apitest.Decode[talkDetailJSON](t, w); len(got.Messages) != 0 {
		t.Errorf("carol's and the admin's messages reached the talk: %s", w.Body)
	}
}

// Talks are for people in the browser: no API token reads one, not even
// the starter's own.
func TestTalksRefuseAPITokens(t *testing.T) {
	f, alice, _, _ := talksFixture(t, apitest.Options{})
	talk := startTalk(t, f, alice, apitest.PersonID("bob"), "Tokens")
	tok := f.NewToken(alice, `{"name":"script","scope":"read-write"}`)
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/talks", ""},
		{"POST", "/api/talks", `{"invitee":"` + apitest.PersonID("bob") + `","topic":"x"}`},
		{"GET", "/api/talks/" + talk.ID, ""},
		{"POST", "/api/talks/" + talk.ID + "/messages", `{"text":"hi"}`},
	} {
		if w := f.Bearer(r.method, r.path, r.body, tok.Token, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s %s with a token: %d %s", r.method, r.path, w.Code, w.Body)
		}
	}
}

func TestTalksInviteSomeoneKnown(t *testing.T) {
	f, alice, _, _ := talksFixture(t, apitest.Options{})
	for name, invitee := range map[string]string{
		"unknown person": apitest.PersonID("zed"),
		"yourself":       apitest.PersonID("alice"),
	} {
		w := f.Do("POST", "/api/talks", `{"invitee":"`+invitee+`","topic":"x"}`, alice)
		p := apitest.Decode[apitest.Problem](t, w)
		if _, ok := p.FieldMessage("body.invitee"); w.Code != http.StatusUnprocessableEntity || !ok {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func TestTalksOffByDefault(t *testing.T) {
	f := apitest.New(t, apitest.Options{People: []apitest.TestPerson{apitest.SignedIn("bob", time.Time{})}})
	alice := f.Session(apitest.PersonID("alice"))
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/talks", ""},
		{"POST", "/api/talks", `{"invitee":"` + apitest.PersonID("bob") + `","topic":"x"}`},
	} {
		if w := f.Do(r.method, r.path, r.body, alice); w.Code != http.StatusNotFound {
			t.Errorf("%s %s while off: %d %s", r.method, r.path, w.Code, w.Body)
		}
	}
}

// Nobody can flood others with invitations: starting talks is limited per
// person.
func TestTalksStartIsLimited(t *testing.T) {
	f, alice, bob, _ := talksFixture(t, apitest.Options{})
	for i := 0; i < talks.StartBurst; i++ {
		startTalk(t, f, alice, apitest.PersonID("bob"), "Talk")
	}
	w := f.Do("POST", "/api/talks", `{"invitee":"`+apitest.PersonID("bob")+`","topic":"one too many"}`, alice)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("start past the limit: %d %s", w.Code, w.Body)
	}
	startTalk(t, f, bob, apitest.PersonID("alice"), "Bob has his own limit")
}

type talkPostedJSON struct {
	Message talkMessageJSON
	Reply   *talkMessageJSON
	Note    string
}

// With AI on, the facilitator answers each message; both people read the
// reply, the model reads only what the two people wrote, by role, with
// their display names, and nobody else's talk.
func TestTalksFacilitatorReplies(t *testing.T) {
	const reply = `{"reply":"Bob, you think Friday is too early. Alice, do you see it the same way?"}`
	p := aitest.New(aitest.Reply{JSON: reply}, aitest.Reply{JSON: reply})
	f, alice, bob, _ := talksFixture(t, apitest.Options{Ai: apitest.AiService(p)})
	other := startTalk(t, f, alice, apitest.PersonID("carol"), "Something else")
	if w := f.Do("POST", "/api/talks/"+other.ID+"/messages", `{"text":"carol's secret plan"}`, alice); w.Code != http.StatusCreated {
		t.Fatalf("post: %d %s", w.Code, w.Body)
	}
	talk := startTalk(t, f, alice, apitest.PersonID("bob"), "Release date")
	w := f.Do("POST", "/api/talks/"+talk.ID+"/messages", `{"text":"Friday is too early."}`, bob)
	if w.Code != http.StatusCreated {
		t.Fatalf("post: %d %s", w.Code, w.Body)
	}
	got := apitest.Decode[talkPostedJSON](t, w)
	if got.Message.Role != "invitee" || got.Reply == nil || got.Reply.Role != "facilitator" || got.Reply.Author != "" ||
		got.Reply.Text != "Bob, you think Friday is too early. Alice, do you see it the same way?" {
		t.Fatalf("posted = %s", w.Body)
	}
	detail := apitest.Decode[talkDetailJSON](t, f.Do("GET", "/api/talks/"+talk.ID, "", alice))
	if len(detail.Messages) != 2 || detail.Messages[1].Role != "facilitator" {
		t.Errorf("alice reads %+v", detail.Messages)
	}
	sent := p.Requests[len(p.Requests)-1].Untrusted
	if !strings.Contains(sent, "Friday is too early.") || !strings.Contains(sent, `starter="Alice"`) || !strings.Contains(sent, `from="invitee"`) ||
		strings.Contains(sent, "carol's secret plan") || strings.Contains(sent, apitest.PersonID("bob")) {
		t.Errorf("sent to the model: %s", sent)
	}
}

// When the model cannot answer, the message is still kept and the poster
// reads why there is no reply.
func TestTalksFacilitatorFailureKeepsTheMessage(t *testing.T) {
	p := aitest.New(aitest.Reply{JSON: `{}`}, aitest.Reply{JSON: `{}`})
	f, alice, _, _ := talksFixture(t, apitest.Options{Ai: apitest.AiService(p)})
	talk := startTalk(t, f, alice, apitest.PersonID("bob"), "Release date")
	w := f.Do("POST", "/api/talks/"+talk.ID+"/messages", `{"text":"Friday."}`, alice)
	got := apitest.Decode[talkPostedJSON](t, w)
	if w.Code != http.StatusCreated || got.Reply != nil || got.Note != reasons.Msg(reasons.MsgAIInvalidAnswer) || got.Message.Text != "Friday." {
		t.Fatalf("posted = %d %s", w.Code, w.Body)
	}
}

type talkStepsJSON struct {
	Rev   int64
	Items []struct {
		What  string
		Owner talkPartyJSON
		Due   string
	}
	AcceptedBy []string
}

type talkStateJSON struct {
	ID       string
	AgreedAt *time.Time
	Steps    talkStepsJSON
}

type talkWithStepsJSON struct{ Talk talkStateJSON }

// The facilitator proposes next steps; both people read them with their
// owners, and once each accepts the same proposal the talk is agreed and
// takes no more messages. Nobody else can accept.
func TestTalksAgreeOnNextSteps(t *testing.T) {
	const proposal = `{"reply":"Do you both accept these steps?","steps":[{"what":"Fix the tests","owner":"invitee","due":"2026-12-18"}]}`
	p := aitest.New(aitest.Reply{JSON: proposal})
	f, alice, bob, carol := talksFixture(t, apitest.Options{Ai: apitest.AiService(p)})
	talk := startTalk(t, f, alice, apitest.PersonID("bob"), "Release date")
	if w := f.Do("POST", "/api/talks/"+talk.ID+"/messages", `{"text":"I fix the tests by Friday."}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("post: %d %s", w.Code, w.Body)
	}
	got := apitest.Decode[talkWithStepsJSON](t, f.Do("GET", "/api/talks/"+talk.ID, "", alice)).Talk
	if got.Steps.Rev != 1 || len(got.Steps.Items) != 1 || got.Steps.Items[0].Owner.ID != apitest.PersonID("bob") ||
		got.Steps.Items[0].Due != "2026-12-18" || got.AgreedAt != nil {
		t.Fatalf("steps = %+v", got)
	}
	if w := f.Do("POST", "/api/talks/"+talk.ID+"/accept", `{"rev":1}`, carol); w.Code != http.StatusNotFound {
		t.Errorf("carol accepts: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/talks/"+talk.ID+"/accept", `{"rev":2}`, alice); w.Code != http.StatusConflict {
		t.Errorf("accept of a proposal not made: %d %s", w.Code, w.Body)
	}
	w := f.Do("POST", "/api/talks/"+talk.ID+"/accept", `{"rev":1}`, alice)
	if got := apitest.Decode[talkStateJSON](t, w); w.Code != http.StatusOK || got.AgreedAt != nil || len(got.Steps.AcceptedBy) != 1 {
		t.Fatalf("alice accepts: %d %s", w.Code, w.Body)
	}
	w = f.Do("POST", "/api/talks/"+talk.ID+"/accept", `{"rev":1}`, bob)
	if got := apitest.Decode[talkStateJSON](t, w); w.Code != http.StatusOK || got.AgreedAt == nil {
		t.Fatalf("bob accepts: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/talks/"+talk.ID+"/messages", `{"text":"one more thing"}`, alice); w.Code != http.StatusConflict {
		t.Errorf("post after agreement: %d %s", w.Code, w.Body)
	}
}

// hooked is a provider that runs before each answer, then answers as next.
type hooked struct {
	before func()
	next   *aitest.Scripted
}

func (h hooked) ID() string { return "hooked" }

func (h hooked) Generate(ctx context.Context, req provider.Request) (provider.Response, error) {
	if h.before != nil {
		h.before()
	}
	return h.next.Generate(ctx, req)
}

// A message saved while the talk got agreed (the facilitator was still
// answering) is kept: 201 with a note, no reply.
func TestTalksMessageKeptWhenAgreedMeanwhile(t *testing.T) {
	const proposal = `{"reply":"Do you both accept?","steps":[{"what":"Fix the tests","owner":"invitee","due":"2026-12-18"}]}`
	h := &hooked{next: aitest.New(aitest.Reply{JSON: proposal}, aitest.Reply{JSON: `{"reply":"Thanks."}`})}
	f, alice, bob, _ := talksFixture(t, apitest.Options{Ai: apitest.AiService(h)})
	talk := startTalk(t, f, alice, apitest.PersonID("bob"), "Release date")
	if w := f.Do("POST", "/api/talks/"+talk.ID+"/messages", `{"text":"I fix the tests."}`, bob); w.Code != http.StatusCreated {
		t.Fatalf("post: %d %s", w.Code, w.Body)
	}
	if w := f.Do("POST", "/api/talks/"+talk.ID+"/accept", `{"rev":1}`, bob); w.Code != http.StatusOK {
		t.Fatalf("bob accepts: %d %s", w.Code, w.Body)
	}
	h.before = func() {
		if w := f.Do("POST", "/api/talks/"+talk.ID+"/accept", `{"rev":1}`, alice); w.Code != http.StatusOK {
			t.Errorf("alice accepts: %d %s", w.Code, w.Body)
		}
	}
	w := f.Do("POST", "/api/talks/"+talk.ID+"/messages", `{"text":"Fine by me."}`, alice)
	got := apitest.Decode[talkPostedJSON](t, w)
	if w.Code != http.StatusCreated || got.Reply != nil || got.Note != reasons.Msg(reasons.MsgTalkAgreed) || got.Message.Text != "Fine by me." {
		t.Fatalf("post while agreed: %d %s", w.Code, w.Body)
	}
}
